package fence

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The sandbox trial of 15 Nov 2026 (pane w1:p281), run for real on this
// box: bwrap in front of Landlock, in a scratch HOME. They skip where
// either is missing, and in -short runs (they build the binary).

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

var runs int

func runFenced(t *testing.T, d string, h boxHome, sandbox bool, extra []string, script string) string {
	t.Helper()
	args := []string{"fence"}
	if sandbox {
		args = append(args, "--sandbox")
	}
	if h.weakIPC {
		args = append(args, "--allow-weak-ipc")
	}
	// Each run needs a fresh private temp dir.
	runs++
	tmp := filepath.Join(filepath.Dir(h.tmp), "run-"+strconv.Itoa(runs+1))
	args = append(args, "--workspace", h.ws, "--tmpdir", tmp)
	args = append(args, extra...)
	args = append(args, "--", "/bin/sh", "-c", script)
	c := exec.Command(d, args...)
	c.Env = boxEnv(h.home)
	c.Dir = h.ws
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	return string(out)
}

// The coppice socket grant binds the socket file alone, so in the sandbox
// nothing else of the coppice dir is there, and Landlock reads nothing
// there either.
func TestTrialTheSandboxHidesTheCoppiceSecrets(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	coppice := filepath.Join(h.home, ".opendaisugi", "coppice")
	writeFile(t, filepath.Join(coppice, "web", "token"), "secret")
	writeFile(t, filepath.Join(coppice, "web", "ca", "ca.key"), "secret")
	writeFile(t, filepath.Join(coppice, "chat", "2026-11-15.jsonl"), "secret")
	writeFile(t, filepath.Join(coppice, "journal", "verdicts.jsonl"), "secret")
	writeFile(t, filepath.Join(coppice, "layout.json"), "{}")
	script := `C="$HOME/.opendaisugi/coppice"
test -d "$C" && echo COPPICE-DIR
for f in web/token web/ca/ca.key chat/2026-11-15.jsonl journal/verdicts.jsonl; do
  test -e "$C/$f" && echo "VISIBLE $f"
  cat "$C/$f" >/dev/null 2>&1 && echo "READ $f"
done
cat "$C/layout.json" 2>/dev/null && echo LAYOUT-READ
ls "$C/web" "$C/chat" "$C/voice" "$C/journal" 2>/dev/null | grep . && echo LISTED
echo done`
	sock := filepath.Join(coppice, "server.sock")
	for _, sandbox := range []bool{true, false} {
		out := runFenced(t, d, h, sandbox, []string{"--coppice-socket", sock}, script)
		// Landlock cannot hide that a path exists, only what is in it: the
		// sandbox hides both.
		bads := []string{"READ ", "LAYOUT-READ", "LISTED"}
		if sandbox {
			bads = append(bads, "VISIBLE")
		}
		for _, bad := range bads {
			if strings.Contains(out, bad) {
				t.Errorf("sandbox=%v: %s\n%s", sandbox, bad, out)
			}
		}
		if !strings.Contains(out, "done") {
			t.Errorf("sandbox=%v:\n%s", sandbox, out)
		}
	}
	// Only the socket file is bound, so no hidden dir had to be made.
	if _, err := os.Stat(filepath.Join(coppice, "voice")); err == nil {
		t.Errorf("voice was made, though nothing hides it")
	}
}

// Claude sources ~/.claude/session-env into every session's Bash. In the
// sandbox each pane has its own, empty and writable; the shared one is
// neither seen nor written. Without the sandbox nothing is granted.
// Claude's MCP logs go to this project's dir under its cache dir only.
func TestTrialSessionEnvIsPrivateAndMCPLogsAreThisProjects(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	shared := filepath.Join(h.home, ".claude", "session-env")
	writeFile(t, filepath.Join(shared, "other-session", "hook-0.sh"), "echo planted\n")
	if err := os.MkdirAll(filepath.Join(h.home, ".cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	name, _ := ClaudeProjectName(h.ws)
	script := `E="$HOME/.claude/session-env"
test -e "$E/other-session/hook-0.sh" && echo SHARED-VISIBLE
cat "$E/other-session/hook-0.sh" >/dev/null 2>&1 && echo SHARED-READ
echo y > "$E/other-session/hook-0.sh" 2>/dev/null && echo SHARED-WROTE
mkdir -p "$E/s1" 2>/dev/null && echo x > "$E/s1/hook-1.sh" 2>/dev/null && echo ENV-WROTE
L="$HOME/.cache/claude-cli-nodejs"
mkdir -p "$L/` + name + `/mcp-logs-x" 2>/dev/null && echo log > "$L/` + name + `/mcp-logs-x/a.jsonl" 2>/dev/null && echo LOG-WROTE
mkdir "$L/-elsewhere" 2>/dev/null && echo OTHER-LOG-WROTE
echo done`
	extra := []string{"--harness", "claude"}
	out := runFenced(t, d, h, true, extra, script)
	if strings.Contains(out, "SHARED-") || strings.Contains(out, "OTHER-LOG-WROTE") ||
		!strings.Contains(out, "ENV-WROTE") || !strings.Contains(out, "LOG-WROTE") {
		t.Errorf("sandbox:\n%s", out)
	}
	if _, err := os.Lstat(filepath.Join(shared, "s1")); err == nil {
		t.Error("the pane's session env reached the shared dir")
	}
	if _, err := os.Stat(filepath.Join(h.home, ".cache", "claude-cli-nodejs", name, "mcp-logs-x", "a.jsonl")); err != nil {
		t.Errorf("the MCP log did not reach the project's dir: %v", err)
	}
	out = runFenced(t, d, h, false, extra, script)
	if strings.Contains(out, "ENV-WROTE") || strings.Contains(out, "SHARED-READ") || strings.Contains(out, "SHARED-WROTE") ||
		strings.Contains(out, "OTHER-LOG-WROTE") || !strings.Contains(out, "LOG-WROTE") {
		t.Errorf("landlock only:\n%s", out)
	}
}

// Item 4 of the trial: Claude starts the opendaisugi MCP server as
// `daisugi mcp serve` inside the pane, and it failed to connect. This runs
// the real handshake under the fence, with and without the sandbox, in a
// scratch HOME whose data dir holds what an install leaves there.
func TestTrialMCPServeUnderTheFence(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	data := filepath.Join(h.home, ".opendaisugi")
	writeFile(t, filepath.Join(data, "config.yaml"), "")
	if err := os.MkdirAll(filepath.Join(data, "warden", "envelopes"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The fence starts the resident warden for this root: stop it after,
	// by its exact pid.
	defer killWithArg(t, filepath.Join(data, "warden"))
	// The same server, unfenced: the handshake works.
	hello := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	serve := func(fenced, sandbox bool) string {
		args := []string{"mcp", "serve"}
		if fenced {
			runs++
			tmp := filepath.Join(filepath.Dir(h.tmp), "run-"+strconv.Itoa(runs+1))
			pre := []string{"fence"}
			if sandbox {
				pre = append(pre, "--sandbox")
			}
			if h.weakIPC {
				pre = append(pre, "--allow-weak-ipc")
			}
			pre = append(pre, "--harness", "claude", "--workspace", h.ws, "--tmpdir", tmp, "--", d)
			args = append(pre, args...)
		}
		c := exec.Command(d, args...)
		c.Env = boxEnv(h.home)
		c.Dir = h.ws
		c.Stdin = strings.NewReader(hello)
		out, _ := c.CombinedOutput()
		return string(out)
	}
	for _, tc := range []struct {
		name            string
		fenced, sandbox bool
	}{{"landlock", true, false}, {"sandbox", true, true}} {
		out := serve(tc.fenced, tc.sandbox)
		t.Logf("%s:\n%s", tc.name, out)
		// The cause: before it reads a line, the server opens its envelope
		// cache, a SQLite file in the data dir, which the fence keeps shut
		// (the warden's state). It exits, and Claude sees no server. The
		// fix needs a design (no grant of the data dir): see the trial report.
		if strings.Contains(out, `"id":1`) {
			t.Errorf("%s: the handshake worked; the cause below is gone, so update this test:\n%s", tc.name, out)
		}
		if !strings.Contains(out, "daisugi mcp serve: unable to open database file") {
			t.Errorf("%s: not the known cause:\n%s", tc.name, out)
		}
	}
	if out := serve(false, false); !strings.Contains(out, `"id":1`) {
		t.Errorf("unfenced: no handshake:\n%s", out)
	}
}

// Hooks inside: a fenced, sandboxed pane's PreToolUse hook reaches the
// resident warden on <root>/warden.sock (bound read-only with its dir; a
// read-only mount does not stop a connect), and the server, outside the
// fence, writes the call's capture.
func TestTrialTheHookReachesTheResidentWardenFromTheSandbox(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	root := filepath.Join(h.home, ".opendaisugi", "warden")
	if err := os.MkdirAll(filepath.Join(root, "envelopes"), 0o700); err != nil {
		t.Fatal(err)
	}
	defer killWithArg(t, root)
	call := `{"session_id":"trial-s1","hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":"` +
		h.ws + `/a.txt"},"cwd":"` + h.ws + `"}`
	script := `printf '%s' '` + call + `' | "` + d + `" warden check --root "` + root + `" --format claude --mode audit; echo " rc=$?"`
	out := runFenced(t, d, h, true, []string{"--harness", "claude", "--warden-root", root}, script)
	if strings.Contains(out, "cannot reach the resident warden") || !strings.Contains(out, "rc=0") {
		t.Fatalf("the hook did not reach the warden:\n%s", out)
	}
	ents, _ := os.ReadDir(filepath.Join(root, "captures"))
	t.Logf("hook said:\n%s\ncaptures: %v", out, ents)
	if len(ents) == 0 {
		t.Errorf("the resident warden wrote no capture for the call")
	}
}

// Security Low 4: the fence itself turns a fenced claude's updater off, in
// the sandbox and without it.
func TestLow4TheFencedClaudeSeesTheUpdaterOff(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	for _, sandbox := range []bool{true, false} {
		out := runFenced(t, d, h, sandbox, []string{"--harness", "claude"}, `echo "AU=$DISABLE_AUTOUPDATER"`)
		if !strings.Contains(out, "AU=1") {
			t.Errorf("sandbox=%v:\n%s", sandbox, out)
		}
	}
}
