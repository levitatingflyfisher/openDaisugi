package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/config"
	"daisugi-verify/internal/pyjson"
)

// One PreToolUse process per tool call (cut card row 7, budget B9): with
// the capture and the warden components both written for Claude Code, the
// warden hook carries --captures-root and no separate record hook is there.
// tests/test_install_one_pretooluse.py holds the Python side.

func installWith(t *testing.T, home string, only map[string]bool) {
	t.Helper()
	ch, err := PlanInstall(Runtimes[0], home, "/opt/bin/daisugi", filepath.Join(home, ".local/share/opendaisugi/warden"), Opts{Only: only})
	if err != nil || ch.Failed {
		t.Fatalf("plan: %v %+v", err, ch)
	}
	if _, err := ApplyChange(ch); err != nil {
		t.Fatal(err)
	}
}

func uninstallWith(t *testing.T, home string, only map[string]bool) {
	t.Helper()
	rv, err := PlanReverseAll(Runtimes[0], home, map[string]bool{}, only)
	if err != nil || rv.Failed {
		t.Fatalf("reverse: %v %+v", err, rv)
	}
	if _, err := ApplyChange(rv); err != nil {
		t.Fatal(err)
	}
}

func preToolUseCommands(t *testing.T, home string) (entries int, cmds []string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, ".claude/settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := pyjson.Loads(string(b))
	if err != nil {
		t.Fatal(err)
	}
	hooks, _ := v.(*pyjson.Object).Value("hooks").(*pyjson.Object)
	if hooks == nil {
		return 0, nil
	}
	pre, _ := hooks.Value("PreToolUse").([]any)
	for _, e := range pre {
		for _, h := range e.(*pyjson.Object).Value("hooks").([]any) {
			cmds = append(cmds, h.(*pyjson.Object).Value("command").(string))
		}
	}
	return len(pre), cmds
}

func TestADefaultInstallWritesOnePreToolUseEntry(t *testing.T) {
	home := freshClaudeHome(t)
	installAll(t, Runtimes[0], home)
	n, cmds := preToolUseCommands(t, home)
	if n != 1 || len(cmds) != 1 {
		t.Fatalf("PreToolUse: %d entries, %q", n, cmds)
	}
	want := " --captures-root " + filepath.Join(home, ".local/share/opendaisugi/captures")
	if config.WardenHookKind(cmds[0]) == config.KindNone || !strings.Contains(cmds[0], want) {
		t.Fatalf("not a warden hook that captures: %q", cmds[0])
	}
	// A second install changes nothing.
	before, _ := os.ReadFile(filepath.Join(home, ".claude/settings.json"))
	installAll(t, Runtimes[0], home)
	after, _ := os.ReadFile(filepath.Join(home, ".claude/settings.json"))
	if string(before) != string(after) {
		t.Fatalf("a second install changed the settings:\n%s\n%s", before, after)
	}
}

func TestCaptureAloneKeepsItsOwnRecordHook(t *testing.T) {
	home := freshClaudeHome(t)
	installWith(t, home, map[string]bool{LayerCapture: true})
	n, cmds := preToolUseCommands(t, home)
	if n != 1 || !config.IsRecordHook(cmds[0], "") {
		t.Fatalf("PreToolUse: %d entries, %q", n, cmds)
	}
}

func TestTheWardenAloneCapturesNothing(t *testing.T) {
	home := freshClaudeHome(t)
	installWith(t, home, map[string]bool{LayerWarden: true})
	_, cmds := preToolUseCommands(t, home)
	if len(cmds) != 1 || strings.Contains(cmds[0], "--captures-root") {
		t.Fatalf("%q", cmds)
	}
}

func TestAFreshWardenHookReplacesASeparateRecordHook(t *testing.T) {
	home := freshClaudeHome(t)
	installWith(t, home, map[string]bool{LayerCapture: true})
	installAll(t, Runtimes[0], home)
	n, cmds := preToolUseCommands(t, home)
	if n != 1 || !strings.Contains(cmds[0], "--captures-root") {
		t.Fatalf("PreToolUse: %d entries, %q", n, cmds)
	}
}

func TestUninstallingCaptureAloneKeepsTheWardenAndStopsCapture(t *testing.T) {
	home := freshClaudeHome(t)
	installAll(t, Runtimes[0], home)
	uninstallWith(t, home, map[string]bool{LayerCapture: true})
	_, cmds := preToolUseCommands(t, home)
	if len(cmds) != 1 || config.WardenHookKind(cmds[0]) == config.KindNone || strings.Contains(cmds[0], "--captures-root") {
		t.Fatalf("%q", cmds)
	}
	uninstallWith(t, home, map[string]bool{LayerWarden: true})
	if n, _ := preToolUseCommands(t, home); n != 0 {
		t.Fatalf("%d PreToolUse entries left", n)
	}
}

// A warden hook an older install wrote takes the capture on a plain install.
func TestAnOlderWardenHookTakesTheCaptureOnAPlainInstall(t *testing.T) {
	home := freshClaudeHome(t)
	installWith(t, home, map[string]bool{LayerWarden: true})
	installAll(t, Runtimes[0], home)
	if n, cmds := preToolUseCommands(t, home); n != 1 || !strings.Contains(cmds[0], "--captures-root") {
		t.Fatalf("PreToolUse: %d entries, %q", n, cmds)
	}
}

const userHookJSON = `{"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/my-own-guard --strict"}]}`

// oldPairWithAUserHook is the settings an install from before the fold
// left: daisugi's separate record hook and its warden hook, beside a hook
// the user wrote.
func oldPairWithAUserHook(t *testing.T, enforce bool) (home, settings string) {
	t.Helper()
	home = freshClaudeHome(t)
	installWith(t, home, map[string]bool{LayerCapture: true})
	ch, err := PlanInstall(Runtimes[0], home, "/opt/bin/daisugi", filepath.Join(home, ".local/share/opendaisugi/warden"),
		Opts{Only: map[string]bool{LayerWarden: true}, Enforce: enforce})
	if err != nil || ch.Failed {
		t.Fatalf("plan: %v %+v", err, ch)
	}
	if _, err := ApplyChange(ch); err != nil {
		t.Fatal(err)
	}
	settings = filepath.Join(home, ".claude/settings.json")
	b, _ := os.ReadFile(settings)
	v, _ := pyjson.Loads(string(b))
	hooks := v.(*pyjson.Object).Value("hooks").(*pyjson.Object)
	user, _ := pyjson.Loads(userHookJSON)
	hooks.Set("PreToolUse", append([]any{user}, hooks.Value("PreToolUse").([]any)...))
	os.WriteFile(settings, []byte(dumpSettings(v)), 0o600)
	_, cmds := preToolUseCommands(t, home)
	if len(cmds) != 3 || !config.IsRecordHook(cmds[1], "") || strings.Contains(cmds[2], "--captures-root") {
		t.Fatalf("not the old pair: %q", cmds)
	}
	return home, settings
}

func backups(settings string) []string {
	m, _ := filepath.Glob(settings + ".bak*")
	return m
}

func TestAPlainReinstallFoldsAnOldPairAndKeepsTheUsersHook(t *testing.T) {
	home, settings := oldPairWithAUserHook(t, false)
	before := len(backups(settings))
	installAll(t, Runtimes[0], home)
	n, cmds := preToolUseCommands(t, home)
	if n != 2 || cmds[0] != "/usr/local/bin/my-own-guard --strict" {
		t.Fatalf("PreToolUse: %d entries, %q", n, cmds)
	}
	want := " --captures-root " + filepath.Join(home, ".local/share/opendaisugi/captures")
	if !strings.Contains(cmds[1], want) || !strings.Contains(cmds[1], " --mode audit ") {
		t.Fatalf("not the folded warden hook: %q", cmds[1])
	}
	if len(backups(settings)) <= before {
		t.Fatalf("no backup made")
	}
	first, _ := os.ReadFile(settings)
	installAll(t, Runtimes[0], home)
	again, _ := os.ReadFile(settings)
	if string(first) != string(again) {
		t.Fatalf("a second install changed the settings")
	}
}

func TestAPlainReinstallFoldsAnOldEnforcePairAndKeepsEnforce(t *testing.T) {
	home, _ := oldPairWithAUserHook(t, true)
	installAll(t, Runtimes[0], home)
	n, cmds := preToolUseCommands(t, home)
	if n != 2 || !strings.Contains(cmds[1], "--captures-root") || !strings.Contains(cmds[1], " --mode enforce ") {
		t.Fatalf("PreToolUse: %d entries, %q", n, cmds)
	}
}

func TestAFoldedUpgradeUninstallsCleanly(t *testing.T) {
	home, _ := oldPairWithAUserHook(t, false)
	installAll(t, Runtimes[0], home)
	uninstallAll(t, Runtimes[0], home)
	if n, cmds := preToolUseCommands(t, home); n != 1 || cmds[0] != "/usr/local/bin/my-own-guard --strict" {
		t.Fatalf("PreToolUse: %d entries, %q", n, cmds)
	}
}

// A record hook daisugi did not write (its own --root) stays.
func TestAUsersOwnRecordHookIsNotFoldedAway(t *testing.T) {
	home := freshClaudeHome(t)
	installWith(t, home, map[string]bool{LayerWarden: true})
	settings := filepath.Join(home, ".claude/settings.json")
	b, _ := os.ReadFile(settings)
	v, _ := pyjson.Loads(string(b))
	hooks := v.(*pyjson.Object).Value("hooks").(*pyjson.Object)
	mine, _ := pyjson.Loads(`{"matcher": "Bash", "hooks": [{"type": "command", "command": "/opt/bin/daisugi hook record --format claude --root /x"}]}`)
	hooks.Set("PreToolUse", append([]any{mine}, hooks.Value("PreToolUse").([]any)...))
	os.WriteFile(settings, []byte(dumpSettings(v)), 0o600)
	installAll(t, Runtimes[0], home)
	_, cmds := preToolUseCommands(t, home)
	if len(cmds) != 2 || cmds[0] != "/opt/bin/daisugi hook record --format claude --root /x" {
		t.Fatalf("%q", cmds)
	}
}

// A warden hook with a config install would not write is left as it is,
// and the capture keeps its own hook.
func TestAWardenHookDaisugiDidNotWriteKeepsTheSeparateCaptureHook(t *testing.T) {
	home := freshClaudeHome(t)
	installWith(t, home, map[string]bool{LayerWarden: true})
	settings := filepath.Join(home, ".claude/settings.json")
	b, _ := os.ReadFile(settings)
	own := strings.Replace(string(b), filepath.Join(home, ".local/share/opendaisugi/warden"), "/elsewhere/warden", 1)
	os.WriteFile(settings, []byte(own), 0o600)
	installAll(t, Runtimes[0], home)
	_, cmds := preToolUseCommands(t, home)
	if len(cmds) != 2 || !strings.Contains(cmds[0], "/elsewhere/warden") || !config.IsRecordHook(cmds[1], "") {
		t.Fatalf("%q", cmds)
	}
}
