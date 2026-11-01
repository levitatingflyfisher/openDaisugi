package warden

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// markChild is a child that writes before (the start of its frame pipe)
// and then hangs past any deadline with the pipe open.
func markChild(t *testing.T, before string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "child.sh")
	script := "#!/bin/sh\nprintf '" + before + "' \"$" + ChildEnv + "\" >&3\nexec sleep 30\n"
	if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe
}

const markLine = `hard-rules-passed %s\n`

func runMark(t *testing.T, exe, mode string) Result {
	t.Helper()
	t0 := time.Now()
	res := RunGuarded(exe, []string{"--mode", mode, "--format", "claude"}, nil, os.Environ(), 500*time.Millisecond)
	if took := time.Since(t0); took > 5*time.Second {
		t.Fatalf("took %s", took)
	}
	return res
}

// A busy box made the warden deny plain reads in audit mode.
// Once the hard rules have passed, nothing after them denies in audit
// mode, so a child past the deadline is an allow, and says why.
func TestATimeoutAfterTheHardRulesInAuditModeAllows(t *testing.T) {
	res := runMark(t, markChild(t, markLine), "audit")
	if res.Crashed || res.Exit != 0 || res.Stdout != "{\"continue\": true}\n" {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(res.Why, "no answer within") || !strings.Contains(res.Why, "hard rules passed") {
		t.Fatalf("why: %q", res.Why)
	}
}

// In enforce mode the mark changes nothing: past the deadline is a deny.
func TestATimeoutAfterTheHardRulesInEnforceModeDenies(t *testing.T) {
	res := runMark(t, markChild(t, markLine), "enforce")
	if !res.Crashed || res.Exit != 2 {
		t.Fatalf("got %+v", res)
	}
}

// Without the mark a slow line may be one a hard rule would refuse, so it
// is denied in audit mode too (GT-15).
func TestATimeoutBeforeTheHardRulesInAuditModeDenies(t *testing.T) {
	for _, before := range []string{"", "hard-rules-passed other\\n", "hard-rules-pass %s\\n"} {
		res := runMark(t, markChild(t, before), "audit")
		if !res.Crashed || res.Exit != 2 {
			t.Fatalf("%q: got %+v", before, res)
		}
	}
}

// A mark followed by a complete frame: the frame is the answer.
func TestAMarkBeforeAFrameLeavesTheFrame(t *testing.T) {
	exe := fakeChild(t, "hard-rules-passed NONCE\n"+allowFrame, "exit 0")
	res := RunGuarded(exe, []string{"--mode", "audit", "--format", "claude"}, nil, os.Environ(), 20*time.Second)
	if res.Crashed || res.Exit != 0 || res.Stdout != "{}\n" || !res.Native {
		t.Fatalf("got %+v", res)
	}
}

// The child writes the mark only once the hard rules have passed: a call
// a hard rule refuses gets none, a plain call gets one.
func TestTheChildMarksOnlyAfterTheHardRules(t *testing.T) {
	root, env := setupAllowAll(t)
	call := func(tool string, input map[string]string) string {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		childMark.once = sync.Once{}
		childMark.f, childMark.line = w, hardRulesMark("N")
		defer func() { childMark.f, childMark.line = nil, nil }()
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": tool, "cwd": "/work", "tool_input": input})
		run(t, root, env, "audit", string(p))
		w.Close()
		b, _ := io.ReadAll(r)
		r.Close()
		return string(b)
	}
	if got := call("Read", map[string]string{"file_path": testDataDir + "/web/token"}); got != "" {
		t.Fatalf("a refused call was marked: %q", got)
	}
	if got := call("Bash", map[string]string{"command": "git status"}); got != "hard-rules-passed N\n" {
		t.Fatalf("a plain call: %q", got)
	}
}
