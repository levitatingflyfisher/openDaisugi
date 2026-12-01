package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/proto"
)

// backgroundWait is the line Claude Code shows above its input box when
// its turn has ended and it waits on an agent it started in the
// background. claude.toml's background_agents_working rule reads it as
// working.
const backgroundWait = `✻ Waiting for 1 background agent to finish`

// A lead that waits on a background agent has ended its turn, and its
// input box takes text. On the floor of 9 November 2026 five stop orders
// to such a lead waited in the queue for 25 minutes, because the pane read
// working for as long as the agent ran. The prompt goes at once, and the
// reply says sent.
func TestAPaneThatWaitsOnABackgroundAgentTakesAPrompt(t *testing.T) {
	s := readyServer(t)
	id := startFake(t, s, "claude", `printf '`+backgroundWait+`\n'; printf '`+promptBox+`'; `+
		`stty -echo; read x; echo "GOT $x"; sleep 10`)
	// The fixture is the state in question: the floor still shows the pane
	// as working, by that rule.
	ev := waitManifest(t, s, id, proto.StateWorking)
	if !strings.Contains(ev.Detail, "rule=background_agents_working") {
		t.Fatalf("detail = %q, want the background agents rule", ev.Detail)
	}
	got := call(t, s, map[string]any{"id": "p", "cmd": "pane.send_text", "pane": id, "text": "stop"})
	res, _ := got.Result.(map[string]any)
	if !got.OK || res["queued"] != nil || res["sent"] != float64(5) {
		t.Fatalf("reply = %+v, want sent at once and not queued", got)
	}
	waitScreen(t, s, id, "GOT stop")
	// The floor's own reading is not changed: the pane still waits on work.
	if ev, ok := s.States().Current(id); ok && ev.Source == proto.SrcManifest && ev.State == proto.StateIdle {
		t.Fatalf("the floor reads the pane %+v, want it not idle by the manifest", ev)
	}
}

// The same line with no input box under it is not a pane that takes text,
// even when the window title says idle: the prompt waits, and the reply
// says queued.
func TestABackgroundWaitWithNoInputBoxStillHoldsAPrompt(t *testing.T) {
	s := readyServer(t)
	release := filepath.Join(t.TempDir(), "go")
	id := startFake(t, s, "claude", `stty -echo; printf '\033]0;✳ claude\007'; printf '`+backgroundWait+`\n'; `+
		`until [ -e '`+release+`' ]; do if read -t 0.1 early; then echo "EARLY $early"; fi; done; `+
		`clear; printf '`+promptBox+`'; read x; echo "GOT $x"; sleep 10`)
	time.Sleep(500 * time.Millisecond)
	if v, ok := s.screenVerdict(id); !ok || v.State != "working" {
		t.Fatalf("the screen reads %+v, want working", v)
	}
	got := call(t, s, map[string]any{"id": "p", "cmd": "pane.send_text", "pane": id, "text": "held"})
	res, _ := got.Result.(map[string]any)
	if !got.OK || res["queued"] != float64(1) || res["sent"] != float64(0) {
		t.Fatalf("reply = %+v, want queued", got)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	text := waitScreen(t, s, id, "GOT held")
	if strings.Contains(text, "EARLY") {
		t.Fatalf("the prompt went to a pane with no input box:\n%s", text)
	}
}

// A turn that is still running holds a prompt, as before: only the wait on
// background work is read as an input box that takes text.
func TestARunningTurnWithAnInputBoxStillHoldsAPrompt(t *testing.T) {
	s := readyServer(t)
	working := `✻ Thinking… (3s · esc to interrupt)`
	id := startFake(t, s, "claude", `stty -echo; printf '`+working+`\n'; printf '`+promptBox+`'; `+
		`if read -t 2 early; then echo "EARLY $early"; fi; `+
		`clear; printf '`+promptBox+`'; read x; echo "GOT $x"; sleep 10`)
	time.Sleep(500 * time.Millisecond)
	if v, ok := s.screenVerdict(id); !ok || v.State != "working" {
		t.Fatalf("the screen reads %+v, want working", v)
	}
	got := call(t, s, map[string]any{"id": "p", "cmd": "pane.send_text", "pane": id, "text": "later"})
	if res, _ := got.Result.(map[string]any); !got.OK || res["queued"] == nil {
		t.Fatalf("reply = %+v, want queued", got)
	}
	text := waitScreen(t, s, id, "GOT later")
	if strings.Contains(text, "EARLY") {
		t.Fatalf("the prompt went into a running turn:\n%s", text)
	}
}
