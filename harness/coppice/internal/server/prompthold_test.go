package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/proto"
)

// echoPane is a pane that prints each line it reads, so a test sees what
// reached it and in which order.
const echoPane = `{"id":"1","cmd":"pane.create","cwd":"%s","cmd_argv":["sh","-c","stty -echo; while read x; do echo \"GOT $x\"; done"],` +
	`"kind":"pty","label":"lead","cols":60,"rows":12}`

// permissionLine is the report Claude Code's Notification hook sends for a
// permission prompt (daisugi hook record --event notification): source
// headless, ask id "harness". The deadline is the hook's own guess.
func permissionLine(pane string, deadline float64) string {
	return fmt.Sprintf(`{"id":"9","cmd":"pane.report_state","pane":%q,"event":`+
		`{"v":1,"ts":1757300000.0,"session_id":"s1","harness":"claude-code","pane":%q,`+
		`"state":"blocked","source":"headless","ask":{"id":"harness","tool":"permission_prompt",`+
		`"summary":"Claude needs your permission to use Bash","deadline":%v},`+
		`"detail":"notification: Claude needs your permission to use Bash"}}`, pane, pane, deadline)
}

// stateLine is a plain report of state from source.
func stateLine(pane, state, source string) string {
	return fmt.Sprintf(`{"id":"8","cmd":"pane.report_state","pane":%q,"event":`+
		`{"v":1,"ts":1757300001.0,"session_id":"s1","harness":"claude-code","pane":%q,`+
		`"state":%q,"source":%q,"detail":"test"}}`, pane, pane, state, source)
}

// heldReply fails unless r is the held answer.
func heldReply(t *testing.T, what string, r map[string]any) {
	t.Helper()
	if r["ok"] != true {
		t.Fatalf("%s: reply %v, want held", what, r)
	}
	res, _ := r["result"].(map[string]any)
	if res["held"] == nil || res["note"] != HeldNote || res["sent"] != float64(0) {
		t.Fatalf("%s: result %v, want held with the note %q", what, res, HeldNote)
	}
}

// replyTo reads lines from next until the reply with id comes, skipping
// events and frames.
func heldReplyTo(t *testing.T, next func() map[string]any, id string) map[string]any {
	t.Helper()
	for i := 0; i < 500; i++ {
		m := next()
		if m["id"] == id {
			if _, ok := m["ok"]; ok {
				return m
			}
		}
	}
	t.Fatalf("no reply with id %q", id)
	return nil
}

func respMap(t *testing.T, r proto.Response) map[string]any {
	t.Helper()
	b, _ := json.Marshal(r)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// noScreen fails when pane id shows want within d.
func noScreen(t *testing.T, s *Server, id, want string, d time.Duration) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if text := screen(t, s, id); strings.Contains(text, want) {
			t.Fatalf("%s shows %q, which a held message must not put there:\n%s", id, want, text)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func holdPane(t *testing.T, s *Server) string {
	t.Helper()
	got := roundTrip(t, s, strings.Replace(echoPane, "%s", t.TempDir(), 1))
	id, _ := result(t, got[0])["pane"].(string)
	return id
}

// While a pane is at a permission prompt, text and keys from another pane,
// and from a program that is not attached to the pane, are held. Nothing
// reaches the pane, even after the hook's own deadline for the ask has
// passed. Once the prompt is answered they go, in the order they came.
func TestTypingIntoAPaneAtAPermissionPromptIsHeldThenDelivered(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	// A deadline long past: the prompt still shows, so the hold stands.
	if got := roundTrip(t, s, permissionLine(id, 1.0)); !got[0].OK {
		t.Fatalf("report: %+v", got[0].Error)
	}
	send, next, stop := streamFacts(t, s, &peerFacts{checked: true, pane: true, paneID: "w1:p9"})
	defer stop()
	send(fmt.Sprintf(`{"id":"a","cmd":"pane.send_text","pane":%q,"text":"1"}`, id))
	heldReply(t, "a pane's send_text", next())
	send(fmt.Sprintf(`{"id":"b","cmd":"pane.send_keys","pane":%q,"keys":["y","enter"]}`, id))
	heldReply(t, "a pane's send_keys", next())
	// An operator connection that is not attached is a program, such as
	// the steward's own process. It is held too.
	got := roundTrip(t, s, fmt.Sprintf(`{"id":"c","cmd":"pane.send_text","pane":%q,"text":"three"}`, id))
	heldReply(t, "an unattached operator's send_text", respMap(t, got[0]))
	got = roundTrip(t, s, fmt.Sprintf(`{"id":"d","cmd":"pane.run","pane":%q,"line":"four"}`, id))
	heldReply(t, "an unattached operator's pane.run", respMap(t, got[0]))

	noScreen(t, s, id, "GOT", 1500*time.Millisecond)

	// The prompt is answered: the harness goes back to work.
	roundTrip(t, s, stateLine(id, "working", "headless"))
	text := waitScreen(t, s, id, "GOT four")
	a, b, c, d := strings.Index(text, "GOT 1"), strings.Index(text, "GOT y"),
		strings.Index(text, "GOT three"), strings.Index(text, "GOT four")
	if a < 0 || !(a < b && b < c && c < d) {
		t.Fatalf("held messages arrived out of order:\n%s", text)
	}
}

// The person at the pane's own keyboard, an operator connection attached
// to the pane, is never held: only the person answers the prompt.
func TestThePersonsOwnKeysAnswerThePrompt(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	roundTrip(t, s, permissionLine(id, 9999999999))
	send, next, stop := stream(t, s)
	defer stop()
	send(fmt.Sprintf(`{"id":"at","cmd":"pane.attach","pane":%q}`, id))
	if r := heldReplyTo(t, next, "at"); r["ok"] != true {
		t.Fatalf("attach: %v", r)
	}
	send(fmt.Sprintf(`{"id":"k","cmd":"pane.send_keys","pane":%q,"keys":["1","enter"]}`, id))
	r := heldReplyTo(t, next, "k")
	if res, _ := r["result"].(map[string]any); r["ok"] != true || res["held"] != nil {
		t.Fatalf("the person's keys: %v, want sent", r)
	}
	waitScreen(t, s, id, "GOT 1")
}

// A view-only attach is not the person's keyboard: it may not type at all.
func TestAViewOnlyAttachIsStillRefused(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	roundTrip(t, s, permissionLine(id, 9999999999))
	send, next, stop := stream(t, s)
	defer stop()
	send(fmt.Sprintf(`{"id":"at","cmd":"pane.attach","pane":%q,"view_only":true}`, id))
	if r := heldReplyTo(t, next, "at"); r["ok"] != true {
		t.Fatalf("attach: %v", r)
	}
	send(fmt.Sprintf(`{"id":"k","cmd":"pane.send_keys","pane":%q,"keys":["1"]}`, id))
	if r := heldReplyTo(t, next, "k"); r["ok"] != false {
		t.Fatalf("a view-only send_keys: %v, want refused", r)
	}
}

// A pane that is not at a prompt takes another pane's text at once, as
// before.
func TestAPaneNotAtAPromptIsNotHeld(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	roundTrip(t, s, stateLine(id, "working", "headless"))
	send, next, stop := streamFacts(t, s, &peerFacts{checked: true, pane: true, paneID: "w1:p9"})
	defer stop()
	send(fmt.Sprintf(`{"id":"a","cmd":"pane.send_text","pane":%q,"text":"now"}`, id))
	r := next()
	if res, _ := r["result"].(map[string]any); r["ok"] != true || res["held"] != nil {
		t.Fatalf("send_text to a working pane: %v, want sent", r)
	}
	waitScreen(t, s, id, "GOT now")
}

// A new message while older ones are held goes behind them, even when the
// prompt has just gone.
func TestANewMessageWaitsBehindHeldOnes(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	roundTrip(t, s, permissionLine(id, 9999999999))
	roundTrip(t, s, fmt.Sprintf(`{"id":"a","cmd":"pane.send_text","pane":%q,"text":"first"}`, id))
	roundTrip(t, s, stateLine(id, "working", "headless"))
	got := roundTrip(t, s, fmt.Sprintf(`{"id":"b","cmd":"pane.send_text","pane":%q,"text":"second"}`, id))
	heldReply(t, "a message behind a held one", respMap(t, got[0]))
	text := waitScreen(t, s, id, "GOT second")
	if i, j := strings.Index(text, "GOT first"), strings.Index(text, "GOT second"); i < 0 || i > j {
		t.Fatalf("out of order:\n%s", text)
	}
}

// One pane holds so many messages at most. Past the cap a message is
// refused, and the sender is told why.
func TestTheHoldIsCapped(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	roundTrip(t, s, permissionLine(id, 9999999999))
	for i := 0; i < maxHeld; i++ {
		got := roundTrip(t, s, fmt.Sprintf(`{"id":"a","cmd":"pane.send_text","pane":%q,"text":"x"}`, id))
		heldReply(t, "within the cap", respMap(t, got[0]))
	}
	got := roundTrip(t, s, fmt.Sprintf(`{"id":"a","cmd":"pane.send_text","pane":%q,"text":"x"}`, id))
	if got[0].OK || !strings.Contains(got[0].Error.Message, "at a permission prompt") {
		t.Fatalf("past the cap: %+v, want a refusal", got[0])
	}
}

// A pane that ends while it holds messages drops them, and the floor and
// each sender pane hear of it.
func TestHeldMessagesForAPaneThatEndsAreDroppedWithANote(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	roundTrip(t, s, permissionLine(id, 9999999999))
	send, next, stop := streamFacts(t, s, &peerFacts{checked: true, pane: true, paneID: "w1:p9"})
	defer stop()
	send(fmt.Sprintf(`{"id":"a","cmd":"pane.send_text","pane":%q,"text":"late"}`, id))
	heldReply(t, "held", next())
	roundTrip(t, s, fmt.Sprintf(`{"id":"x","cmd":"pane.close","pane":%q}`, id))
	end := time.Now().Add(5 * time.Second)
	for {
		got := roundTrip(t, s, `{"id":"n","cmd":"floor.notes"}`)
		b, _ := json.Marshal(result(t, got[0])["notes"])
		if strings.Contains(string(b), "held message") && strings.Contains(string(b), `"to":"w1:p9"`) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no drop note for the sender: %s", b)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// screenPrompt starts a fake harness pane that draws a real permission
// prompt from the fixtures, then echoes what it reads.
func screenPrompt(t *testing.T, s *Server, harness, fixture string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "screens", harness, fixture))
	if err != nil {
		t.Fatal(err)
	}
	var body []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "#rule:") || strings.HasPrefix(line, "#osc_") {
			continue
		}
		body = append(body, line)
	}
	f := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(f, []byte(strings.Join(body, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return startFake(t, s, harness, "stty -echo; cat "+f+`; read x; echo "ANSWERED $x"; sleep 20`)
}

// With no hook report at all, the screen read alone holds typing into a
// pane that shows Claude Code's or Codex's permission prompt. A bare Enter
// and a "1" are exactly what would answer it.
func TestAPromptOnTheScreenHoldsTypingToo(t *testing.T) {
	for _, c := range []struct{ harness, fixture string }{
		{"claude", "blocked-12.txt"}, {"claude", "blocked-13.txt"}, {"codex", "blocked-3.txt"},
	} {
		t.Run(c.harness+"/"+c.fixture, func(t *testing.T) {
			s := readyServer(t)
			id := screenPrompt(t, s, c.harness, c.fixture)
			waitManifest(t, s, id, proto.StateBlocked)
			send, next, stop := streamFacts(t, s, &peerFacts{checked: true, pane: true, paneID: "w1:p9"})
			defer stop()
			for i, line := range []string{
				`{"id":"k","cmd":"pane.send_keys","pane":%q,"keys":["1"]}`,
				`{"id":"e","cmd":"pane.send_text","pane":%q,"text":""}`,
				`{"id":"t","cmd":"pane.send_text","pane":%q,"text":"y","enter":false}`,
			} {
				send(fmt.Sprintf(line, id))
				heldReply(t, fmt.Sprintf("line %d", i), next())
			}
			got := call(t, s, map[string]any{"id": "o", "cmd": "pane.send_keys", "pane": id, "keys": []string{"enter"}})
			heldReply(t, "an unattached operator's Enter", respMap(t, got))
			noScreen(t, s, id, "ANSWERED", 1500*time.Millisecond)
		})
	}
}

// hostAskLine is the report the warden sends the moment it answers a
// PreToolUse call with ask (warden._maybe_report_state): source warden,
// state blocked, the harness ask id, before Claude Code draws its prompt.
func hostAskLine(pane string, deadline float64) string {
	return fmt.Sprintf(`{"id":"7","cmd":"pane.report_state","pane":%q,"event":`+
		`{"v":1,"ts":1757300000.0,"session_id":"s1","harness":"claude-code","pane":%q,`+
		`"state":"blocked","source":"warden","ask":{"id":"harness","tool":"Bash",`+
		`"summary":"grep -rn","deadline":%v,"tier":"undoable"},`+
		`"detail":"asking the person: the warden could not read this line",`+
		`"verdict":{"decision":"ask","tool":"Bash","clause":""},"mode":"enforcing"}}`, pane, pane, deadline)
}

// The warden marks the pane blocked when it asks, before the prompt is on
// the screen. Typing from anyone but the person is held from that moment,
// with nothing on the screen yet, and goes once a later warden report says
// the call moved on.
func TestTheWardensAskHoldsTypingBeforeThePromptIsDrawn(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	if got := roundTrip(t, s, hostAskLine(id, nowSeconds()+90)); !got[0].OK {
		t.Fatalf("report: %+v", got[0].Error)
	}
	send, next, stop := streamFacts(t, s, &peerFacts{checked: true, pane: true, paneID: "w1:p9"})
	defer stop()
	send(fmt.Sprintf(`{"id":"a","cmd":"pane.send_text","pane":%q,"text":"1"}`, id))
	heldReply(t, "a pane's send_text", next())
	got := roundTrip(t, s, fmt.Sprintf(`{"id":"c","cmd":"agent.prompt","pane":%q,"text":"note"}`, id))
	heldReply(t, "an unattached operator's prompt", respMap(t, got[0]))
	noScreen(t, s, id, "GOT", 1500*time.Millisecond)
	// The person answered and the next tool call reached the warden.
	roundTrip(t, s, stateLine(id, "working", "warden"))
	waitScreen(t, s, id, "GOT 1")
}

// A pane reports only for itself: pane w1:p9 cannot mark another pane
// blocked and so hold the typing meant for it.
func TestAPaneCannotMarkAnotherPaneBlocked(t *testing.T) {
	s := newAgentServer(t)
	id := holdPane(t, s)
	send, next, stop := streamFacts(t, s, &peerFacts{checked: true, pane: true, paneID: "w1:p9"})
	defer stop()
	send(hostAskLine(id, nowSeconds()+90))
	if r := next(); r["ok"] == true {
		t.Fatalf("pane w1:p9 marked %s blocked: %v", id, r)
	}
	got := roundTrip(t, s, fmt.Sprintf(`{"id":"c","cmd":"pane.send_text","pane":%q,"text":"go"}`, id))
	if r := respMap(t, got[0]); r["ok"] != true {
		t.Fatalf("send: %v", r)
	} else if res, _ := r["result"].(map[string]any); res["held"] != nil {
		t.Fatalf("a refused report held the typing: %v", res)
	}
	waitScreen(t, s, id, "GOT go")
}
