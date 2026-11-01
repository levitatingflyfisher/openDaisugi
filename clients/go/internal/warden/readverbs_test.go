package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A read of daisugi is never refused; the tree refuses escalation only.
// The Go twin of tests/test_warden_read_verbs.py.

var readVerbReads = []string{
	"daisugi agent-profiles list",
	"daisugi agent-profiles list --json",
	"daisugi agent-profiles list --help",
	"daisugi tree run --help",
	"daisugi tree run -h",
	"daisugi pando tend --profile inkling --show-profile",
	"daisugi pando pending",
	"daisugi pando branches",
	"daisugi pando --store work log",
	"daisugi pando log",
	"daisugi pando view",
	"daisugi pando recall word -k 3",
	"daisugi pando zoom 0 1",
	"daisugi pando date 7",
	"daisugi pando profile",
	"daisugi pando tend --dry-run",
	"daisugi pando tend --profile p --trial 3 --report /w/out/report.json",
	"daisugi install --help",
	"daisugi warden disarm --help",
	"daisugi rank record --help",
	"daisugi recipe apply warden",
	"daisugi tree status",
	"daisugi tree check p.json c.json",
	"daisugi calls",
	"daisugi calls --since 24h --json",
	"daisugi improve calls",
	"daisugi improve calls --no-replay --json",
	"daisugi improve list",
	"daisugi improve list --json",
}

// The improver's analysis only reads; --propose writes proposals to the
// data home, so it is a write like daisugi's other writes there. list
// reads; apply and revert change what every door does, so they write.
func TestImproveCallsReadsUnlessItProposes(t *testing.T) {
	for cmd, want := range map[string]bool{
		"improve list":                              true,
		"improve list --json":                       true,
		"improve apply 0123456789abcdef":            false,
		"improve revert 0123456789abcdef":           false,
		"improve calls":                             true,
		"improve calls --no-replay --json":          true,
		"improve calls --propose":                   false,
		"improve calls --since 7d --propose --json": false,
		"improve": true,
	} {
		if got := verbIsRead(strings.Fields(cmd), nil, false, ""); got != want {
			t.Errorf("%s: read %v, want %v", cmd, got, want)
		}
	}
}

var readVerbWrites = map[string]string{
	"daisugi agent-profiles bundle --fd 3": treeKeyRefusal,
	"daisugi pando profile inkling":        pandoRefusal,
	"daisugi pando tend --profile inkling": pandoRefusal,
	"daisugi pando append hi":              pandoRefusal,
	"daisugi pando --store work tend":      pandoRefusal,
	"daisugi pando --store log tend":       pandoRefusal,
	"daisugi pando --data-dir HOME/w/d tend --profile p --trial 3 --report HOME/w/d/r.json": pandoRefusal,
	"daisugi pando tend --profile p --trial 3 --report r.json --data-dir .":                 pandoRefusal,
	"daisugi pando import --dry-run --propose f.json":                                       pandoRefusal,
	"daisugi tree end s2":                                                         treeEndRefusal,
	"daisugi tree answer a1 allow":                                                treeAnswerRefusal,
	"daisugi tree root e.json --session s9":                                       treeRegisterRefusal,
	"daisugi warden register e.json --session s1":                                 treeRegisterRefusal,
	"daisugi tree run --parent top --profile default -":                           treeParentRefusal,
	"daisugi tree run --profile default -":                                        treeParentRefusal,
	"daisugi tree spawn c.json --parent top --session s2":                         treeParentRefusal,
	"daisugi tree run --parent s1 --root /tmp/w --profile default -":              treeElsewhereRefusal,
	"daisugi tree run --parent s1 --data-dir /tmp/d --profile default -":          treeElsewhereRefusal,
	"OPENDAISUGI_HOME=/tmp/d daisugi tree run --parent s1 --profile default -":    treeElsewhereRefusal,
	"env -u DAISUGI_SPRIG_FENCE daisugi tree run --parent s1 --profile default -": treeElsewhereRefusal,
}

var readVerbStarts = []string{
	"daisugi tree run --parent s1 --profile default -",
	"daisugi tree run --parent=s1 --profile inkling --tokens 1000 -",
	"daisugi tree spawn c.json --parent s1 --session s1-c1",
	"daisugi tree adopt b1",
	"daisugi tree prune-branches",
}

type verbHome struct {
	home, root, cwd string
}

func newVerbHome(t *testing.T) verbHome {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	root := filepath.Join(home, ".opendaisugi", "warden")
	if err := os.MkdirAll(filepath.Join(root, "envelopes"), 0o700); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(home, "w")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	env, _ := json.Marshal(map[string]any{
		"generated_by": "test", "task": "read verbs",
		"permissions": map[string]any{
			"file_read": []string{"**"}, "file_write": []string{cwd + "/**"},
			"shell": true, "shell_allowlist": []string{"daisugi", "env", "ls"},
		},
	})
	if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), env, 0o600); err != nil {
		t.Fatal(err)
	}
	return verbHome{home: home, root: root, cwd: cwd}
}

func (h verbHome) run(cmd string, ask bool) Result {
	cmd = strings.ReplaceAll(cmd, "HOME/", h.home+"/")
	in := map[string]any{"session_id": "s1", "tool_use_id": "tu1", "tool_name": "Bash", "cwd": h.cwd,
		"tool_input": map[string]any{"command": cmd}, "hook_event_name": "PreToolUse",
		"permission_mode": "default"}
	p, _ := json.Marshal(in)
	argv := []string{"--mode", "enforce", "--root", h.root, "--format", "claude"}
	if ask {
		argv = append(argv, "--claude-ask")
	}
	return Run(argv, p, []string{"HOME=" + h.home, "PATH=/usr/bin:/bin"})
}

func TestAReadOfDaisugiIsNeverRefused(t *testing.T) {
	h := newVerbHome(t)
	for _, cmd := range readVerbReads {
		if res := h.run(cmd, false); res.Exit != 0 {
			t.Errorf("%s: exit %d %s", cmd, res.Exit, res.Stderr)
		}
	}
}

func TestEachWriteTwinKeepsItsRule(t *testing.T) {
	h := newVerbHome(t)
	for cmd, why := range readVerbWrites {
		res := h.run(cmd, false)
		if res.Exit != 2 || !strings.Contains(res.Stderr, why) {
			t.Errorf("%s: exit %d %q, want %q", cmd, res.Exit, res.Stderr, why)
		}
	}
}

func TestAChildUnderTheCallersOwnNodeIsAllowed(t *testing.T) {
	h := newVerbHome(t)
	for _, cmd := range readVerbStarts {
		if res := h.run(cmd, true); res.Exit != 0 || strings.Contains(res.Stdout, "ask") {
			t.Errorf("%s: exit %d stdout %q stderr %q", cmd, res.Exit, res.Stdout, res.Stderr)
		}
	}
}

func TestAPandoWriteAsksWhereTheHostCanAsk(t *testing.T) {
	h := newVerbHome(t)
	why := askReason(t, "pando profile", h.run("daisugi pando profile inkling", true))
	if !strings.Contains(why, pandoRefusal) {
		t.Fatalf("reason %q", why)
	}
}

func TestAnEscalationNeverAsks(t *testing.T) {
	h := newVerbHome(t)
	for _, cmd := range []string{
		"daisugi tree end s2",
		"daisugi agent-profiles bundle --fd 3",
		"daisugi tree run --parent top --profile default -",
		"daisugi warden disarm",
		"daisugi pando append hi; daisugi warden disarm",
	} {
		if res := h.run(cmd, true); res.Exit != 2 {
			t.Errorf("%s: exit %d stdout %q", cmd, res.Exit, res.Stdout)
		}
	}
}
