package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The standing rules judge what a call touches, not the words
// in it. Each allowed case was refused on 13 Nov 2026 (or, for 1, 2 and 4,
// in the form the refusal took then) and passes now; each refused case
// keeps refusing. tests/test_warden_standing_rules.py holds the oracle to the
// same list.

func standingHome(t *testing.T) (home, root string, env []string) {
	t.Helper()
	home = filepath.Join(t.TempDir(), "home")
	root = filepath.Join(home, ".opendaisugi", "warden")
	for _, d := range []string{"code/app/android", ".pub-cache/hosted/pub.dev/flutter_onnxruntime-1.4.0",
		".gradle/wrapper/dists", ".config/go", ".cache/go-build", "scratch/reports", ".config/coppice",
		".opendaisugi/warden/envelopes"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), []byte(allowAllEnvelope), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, root, []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
}

func standingRun(t *testing.T, root string, env []string, tool string, input map[string]string, cwd string) Result {
	t.Helper()
	p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": tool, "cwd": cwd, "tool_input": input})
	return Run([]string{"--mode", "audit", "--root", root, "--format", "claude"}, p, env)
}

var standingAllowed = map[string]string{
	"1 grep in a pub-cache plugin":             "grep -rn onnx ~/.pub-cache/hosted/pub.dev/flutter_onnxruntime-1.4.0/",
	"2 ls the gradle dists":                    "ls ~/.gradle/wrapper/dists",
	"2 gradle under allotment":                 "daisugi allotment run --ram 5G -- ./gradlew assembleDebug",
	"2 find the apks":                          "find android -name '*.apk'",
	"3 go env and the module cache":            `grep -rn "lead-gpu-2dscheduler" ~/.config/go/env "$(go env GOMODCACHE)/go.mitchellh.com"`,
	"4 git stash pop":                          "git stash pop",
	"4 cp into a pando package":                "cp /var/tmp/od/x/a.go clients/go/pando/",
	"4 cp after a cd it cannot follow":         `cd "$(git rev-parse --show-toplevel)" && cp /var/tmp/od/x/a.go clients/go/pando/`,
	"4 rm a scratch dir":                       "rm -rf /var/tmp/od/x",
	"5 heredoc report naming the floor config": "cat > ~/scratch/reports/r.md <<'EOF'\nedit ~/.config/coppice/coppice.toml\nEOF",
	"5 echo naming the floor config":           `echo "edit ~/.config/coppice/coppice.toml" > note.md`,
	"6 heredoc report naming the store": "cat > ~/scratch/reports/x.md <<'EOF'\nrun daisugi pando import a.jsonl\n" +
		"then look in ~/.opendaisugi/pando/work/main/*.jsonl\nEOF",
	"7 pando help":                   "daisugi pando --help",
	"7 pando import help":            "daisugi pando import --help",
	"7 pando import dry run":         "daisugi pando import --from claude --dry-run",
	"7 pando tend dry run":           "daisugi pando tend --dry-run",
	"5 echo naming an operator verb": "echo daisugi warden disarm",
	"8 go env":                       "go env GOWORK GOFLAGS CGO_LDFLAGS PKG_CONFIG",
	"8 a module's cgo flags":         `grep -rn "pkg-config\|#cgo LDFLAGS" "$(go list -m -f '{{.Dir}}' go.mitchellh.com/libghostty)"/*.go`,
	"8 the go build cache":           "grep -rl lead-gpu-2dscheduler ~/.cache/go-build",
	"8 the go env file":              "grep -n lead-gpu-2dscheduler ~/.config/go/env",
	"8 the module cache":             `grep -rln lead-gpu-2dscheduler "$(go env GOMODCACHE)"/cache/download`,
	"9 a script that edits a test file": "python3 - <<'EOF'\nfrom pathlib import Path\n" +
		"p = Path('harness/coppice/internal/server/messages_test.go')\n" +
		`s = p.read_text().replace('{"cmd":"floor.chat"}', '{"cmd": "floor.chat"}')` + "\n" +
		"p.write_text(s)\nEOF",
}

func TestOrdinaryWorkPassesTheStandingRules(t *testing.T) {
	home, root, env := standingHome(t)
	for name, c := range standingAllowed {
		res := standingRun(t, root, env, "Bash", map[string]string{"command": c}, filepath.Join(home, "code", "app"))
		if res.Exit != 0 {
			t.Errorf("%s: %q was refused: %s", name, c, res.Stderr)
		}
	}
}

var standingRefused = map[string][2]string{
	"the warden's own folder":           {"ls ~/.opendaisugi/warden", wardenReadRefusal},
	"a file in the warden's folder":     {"cat ~/.opendaisugi/warden/audit/s1.jsonl", wardenReadRefusal},
	"a pando write":                     {"daisugi pando append x", pandoRefusal},
	"a pando import":                    {"daisugi pando import --from claude", pandoRefusal},
	"a dry run that proposes":           {"daisugi pando import --dry-run --propose p.jsonl", pandoRefusal},
	"a dry run word as a value":         {"daisugi pando import --branch --dry-run", pandoRefusal},
	"a help word as a value":            {"daisugi pando append --store --help x", pandoRefusal},
	"a redirect into the store":         {"echo x > ~/.opendaisugi/pando/work/main/a.jsonl", paneRefusal},
	"an rm in the store":                {"rm ~/.opendaisugi/pando/work/main/a.jsonl", paneRefusal},
	"the floor's token":                 {"cat ~/.config/coppice/token", floorRefusal},
	"a .env file":                       {"cat .env", secretRefusal},
	"a .env file by path":               {"cat ~/code/app/.env.local", secretRefusal},
	"an ssh key":                        {"cat ~/.ssh/id_ed25519", secretRefusal},
	"a key file":                        {"cp server.key /tmp/x", secretRefusal},
	"an edit of the floor's config":     {"sed -i s/a/b/ ~/.config/coppice/coppice.toml", floorRefusal},
	"a heredoc piped to a shell":        {"cat <<'EOF' | sh\nsed -i s/a/b/ ~/.config/coppice/coppice.toml\nEOF", floorRefusal},
	"a heredoc into the floor's config": {"cat > ~/.config/coppice/coppice.toml <<'EOF'\nx = 1\nEOF", floorRefusal},
	"an echo run by eval":               {`eval "$(echo sed -i s/a/b/ ~/.config/coppice/coppice.toml)"`, homeOpaqueRefusal},
	"a chat file":                       {"cat ~/.opendaisugi/coppice/chat/2026-11-13.jsonl", paneRefusal},
	"a chat read from outside the pane": {`setsid python3 -c 'import socket; send({"cmd":"floor.chat"})'`, chatRefusal},
	"the chat on another socket":        {`python3 -c 'send({"cmd":"pane.messages"})' --socket /run/x.sock`, chatRefusal},
}

func TestTheStandingRulesStillRefuse(t *testing.T) {
	home, root, env := standingHome(t)
	for name, c := range standingRefused {
		res := standingRun(t, root, env, "Bash", map[string]string{"command": c[0]}, filepath.Join(home, "code", "app"))
		want := "openDaisugi warden: DENIED — " + c[1] + " The owner can allow this one call with a tap on the phone: "
		if res.Exit != 2 || !strings.HasPrefix(res.Stderr, want) {
			t.Errorf("%s: %q: got exit %d %q, want %q", name, c[0], res.Exit, res.Stderr, want)
		}
	}
}

func TestReadToolsOnTheWardenFolderAndSecrets(t *testing.T) {
	home, root, env := standingHome(t)
	read := func(path string) Result {
		return standingRun(t, root, env, "Read", map[string]string{"file_path": path}, "/work")
	}
	if res := read(filepath.Join(root, "envelopes", "default.json")); res.Exit != 2 || !strings.Contains(res.Stderr, wardenReadRefusal) {
		t.Errorf("warden folder read: %+v", res)
	}
	if res := read("/work/.env"); res.Exit != 2 || !strings.Contains(res.Stderr, secretRefusal) {
		t.Errorf(".env read: %+v", res)
	}
	for _, p := range []string{"/work/.env.example", "/work/id_ed25519.pub", filepath.Join(home, ".opendaisugi", "notes.md")} {
		if res := read(p); res.Exit != 0 {
			t.Errorf("%s was refused: %s", p, res.Stderr)
		}
	}
}

// A standing refusal writes a proposal; the owner's approval lets that one
// call pass once; the second run and any other call stay refused.
func TestTheOwnerApprovesOneRefusedCallOnce(t *testing.T) {
	home, root, env := standingHome(t)
	env = append(env, "COPPICE_PANE=p7")
	cwd := filepath.Join(home, "code", "app")
	cmd := "sed -i s/a/b/ ~/.config/" + "coppice/coppice.toml"
	bash := func(c, session string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": session, "tool_name": "Bash", "cwd": cwd,
			"tool_input": map[string]string{"command": c}})
		return Run([]string{"--mode", "audit", "--root", root, "--format", "claude"}, p, env)
	}
	pid := CommandID("shell", cwd, "s1", cmd)
	res := bash(cmd, "s1")
	want := "openDaisugi warden: DENIED — " + floorRefusal + " The owner can allow this one call with a tap on the phone: " + pid + "\n"
	if res.Exit != 2 || res.Stderr != want {
		t.Fatalf("first refusal: %+v", res)
	}
	raw, err := os.ReadFile(filepath.Join(root, "proposals", pid+".json"))
	var prop map[string]any
	if err != nil || json.Unmarshal(raw, &prop) != nil || prop["detail"] != cmd || prop["pane"] != "p7" ||
		prop["sessionId"] != "s1" || prop["rule"] != floorRefusal || prop["kind"] != "command" {
		t.Fatalf("proposal: %v %s", err, raw)
	}
	if why, err := ApproveCommand(root, pid, "local"); why != "" || err != nil {
		t.Fatalf("approve: %q %v", why, err)
	}
	if res := bash(cmd+" ", "s1"); res.Exit != 2 {
		t.Fatalf("a different command passed: %+v", res)
	}
	if res := bash(cmd, "s2"); res.Exit != 2 {
		t.Fatalf("another session passed: %+v", res)
	}
	if res := bash(cmd, "s1"); res.Exit != 0 {
		t.Fatalf("the approved command was refused: %+v", res)
	}
	if res := bash(cmd, "s1"); res.Exit != 2 {
		t.Fatalf("the approval was honored twice: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, "proposals", pid+".json")); err != nil {
		t.Fatalf("the second refusal wrote no proposal: %v", err)
	}
}

func TestApproveRefusesWhatIsNotALiveCommandProposal(t *testing.T) {
	_, root, _ := standingHome(t)
	if why, _ := ApproveCommand(root, "../x", "local"); !strings.Contains(why, "not a command proposal id") {
		t.Errorf("bad id: %q", why)
	}
	if why, _ := ApproveCommand(root, "cmd-0123456789abcdef", "local"); !strings.Contains(why, "no proposal") {
		t.Errorf("missing: %q", why)
	}
	if err := os.MkdirAll(filepath.Join(root, "proposals"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"id": "cmd-0123456789abcdef", "kind": "command", "expiresAt": 1.0}`
	if err := os.WriteFile(filepath.Join(root, "proposals", "cmd-0123456789abcdef.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if why, _ := ApproveCommand(root, "cmd-0123456789abcdef", "local"); !strings.Contains(why, "expired") {
		t.Errorf("expired: %q", why)
	}
}

func TestCommandIDMatchesTheOracle(t *testing.T) {
	// ask.command_id("Bash", "/work", "s1", "cat .env") in the oracle.
	if got := CommandID("Bash", "/work", "s1", "cat .env"); got != standingOracleID {
		t.Fatalf("got %s", got)
	}
}

const standingOracleID = "cmd-80c96061095c3905"
