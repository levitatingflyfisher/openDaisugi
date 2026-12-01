package tui

import (
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/textwidth"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func chatModel() *Model {
	m := tiledModel()
	m.Rows = append(m.Rows, Row{ID: "f", Label: "helper", Harness: "claude", State: "idle"})
	m.StewardID = "f"
	m.Tiles = tiles.New(tiles.One, 1)
	m.SelectConversation("f")
	m.Chat = []ChatMsg{
		{ID: "c1", Role: "owner", Text: "start the import fix"},
		{ID: "c2", Role: "agent", Text: "Started billing-import and checked status."},
		{ID: "c3", Role: "agent", Tool: "Bash ls"},
	}
	return m
}

func TestTheChatWindowDrawsMessagesCleanly(t *testing.T) {
	m := chatModel()
	joined := stripSGR(strings.Join(Render(m, 120, 30), "\n"))
	for _, want := range []string{"you start the import fix", "Started billing-import", "· Bash ls"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("chat viewport lacks %q:\n%s", want, joined)
		}
	}
}

func TestAChatLineIsNeverWiderThanTheWindowAndWrapsWords(t *testing.T) {
	msgs := []ChatMsg{{ID: "c1", Role: "agent", Text: strings.Repeat("word ", 40)}, {Role: "note", Text: "Session started."}}
	rows := chatRows(msgs, 30)
	if len(rows) < 6 {
		t.Fatalf("a long reply did not wrap: %d lines", len(rows))
	}
	for _, r := range rows {
		if w := textwidth.Width(stripSGR(r)); w != 30 {
			t.Fatalf("line is %d cells, want 30: %q", w, r)
		}
	}
}

func TestAChatShowsItsNewestLinesWhenTheWindowIsShort(t *testing.T) {
	m := chatModel()
	got := chatLines(m, 40, 2)
	if len(got) != 2 || !strings.Contains(stripSGR(got[1]), "Bash ls") {
		t.Fatalf("a short window should keep the newest lines: %q", got)
	}
	if empty := chatLines(&Model{}, 40, 3); len(empty) != 1 || !strings.Contains(stripSGR(empty[0]), "No messages yet") {
		t.Fatalf("an empty chat says nothing: %q", empty)
	}
}

func TestAReplyNoWindowShowedIsUnseenUntilTheChatIsDrawn(t *testing.T) {
	m := chatModel()
	if lastReply(m.Chat) != "c2" {
		t.Fatalf("lastReply = %q, want c2", lastReply(m.Chat))
	}
	if !m.chatUnseen() {
		t.Fatal("a reply was seen before any window drew it")
	}
	Render(m, 120, 30)
	if m.chatUnseen() {
		t.Fatal("the chat window drew the reply but it is still unseen")
	}
	m.Chat = append(m.Chat, ChatMsg{ID: "c4", Role: "agent", Text: "Done."})
	if !m.chatUnseen() {
		t.Fatal("a newer reply is not unseen")
	}
}

func TestDecodeChatKeepsRolesAndToolNames(t *testing.T) {
	got := decodeChat(map[string]any{"messages": []any{
		map[string]any{"id": "c1", "role": "owner", "text": "hi"},
		map[string]any{"id": "c2", "role": "agent", "tool": "Bash"},
		"junk",
	}})
	if len(got) != 2 || got[0].Role != "owner" || got[1].Tool != "Bash" {
		t.Fatalf("decodeChat = %+v", got)
	}
}
