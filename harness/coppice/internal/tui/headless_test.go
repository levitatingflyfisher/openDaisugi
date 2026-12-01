package tui

import (
	"testing"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func TestComposerSendsAgentPromptForHeadlessConversation(t *testing.T) {
	sock := newAnswerSocket(t, never)
	m := &Model{
		Rows:    []Row{{ID: "h1", Label: "sprig-job", Harness: "sprig", Kind: KindHeadless, State: "idle"}},
		Tiles:   tiles.New(tiles.One, 1),
		Screens: map[string]*attach.Screen{},
	}
	m.SelectConversation("h1")
	f := testFloor(m, 120)
	f.o.Socket = sock.path

	for _, b := range []byte("add unit tests\r") {
		if _, err := f.handle(key{kind: keyByte, b: b}); err != nil {
			t.Fatal(err)
		}
	}
	reqs := sock.requests()
	if len(reqs) != 1 || reqs[0]["cmd"] != "agent.prompt" || reqs[0]["pane"] != "h1" || reqs[0]["text"] != "add unit tests" {
		t.Fatalf("requests = %v, want agent.prompt for h1", reqs)
	}
	if d, _ := m.Draft("h1"); d != "" {
		t.Fatalf("draft should clear after send, got %q", d)
	}
}

func TestComposerKeepsDraftOnServerRefusal(t *testing.T) {
	sock := newAnswerSocket(t, func(req map[string]any) string {
		if req["cmd"] == "agent.prompt" {
			return "a turn is already running"
		}
		return ""
	})
	m := &Model{
		Rows:    []Row{{ID: "h1", Label: "sprig-job", Harness: "sprig", Kind: KindHeadless, State: "working"}},
		Tiles:   tiles.New(tiles.One, 1),
		Screens: map[string]*attach.Screen{},
	}
	m.SelectConversation("h1")
	f := testFloor(m, 120)
	f.o.Socket = sock.path

	for _, b := range []byte("second message\r") {
		if _, err := f.handle(key{kind: keyByte, b: b}); err != nil {
			t.Fatal(err)
		}
	}
	if d, _ := m.Draft("h1"); d != "second message" {
		t.Fatalf("draft must be preserved on refusal, got %q", d)
	}
	if m.Message != "a turn is already running" {
		t.Fatalf("message = %q", m.Message)
	}
}

func TestRawTerminalRefusesHeadlessConversationGracefully(t *testing.T) {
	m := &Model{
		Rows:    []Row{{ID: "h1", Label: "sprig-job", Harness: "sprig", Kind: KindHeadless, State: "idle"}},
		Tiles:   tiles.New(tiles.One, 1),
		Screens: map[string]*attach.Screen{},
	}
	m.SelectConversation("h1")
	f := testFloor(m, 120)
	if _, err := f.handle(key{kind: keyByte, b: 0x14}); err != nil {
		t.Fatal(err)
	}
	if m.RawPTY {
		t.Fatal("headless conversation must not enter RawPTY")
	}
	if m.Message == "" {
		t.Fatal("expected clear explanation when pressing ctrl-t on headless conversation")
	}
}
