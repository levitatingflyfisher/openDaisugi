package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Held messages survive a restart. A message held at a permission prompt
// lived only in the server's memory, so a server stop, or a pane killed
// for memory, lost it with no word to anyone. Now the held queue is on
// disk. A held prompt (agent.prompt) is kept like any waiting prompt and
// goes to the pane that comes back. Held keys and text are never typed
// into a new session, where a "1" or a "y" could answer a new prompt: one
// floor note says how many were lost, for which pane, and from whom.

func heldOnDisk(s *Server) string {
	b, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, heldFile))
	return string(b)
}

// holdTwo puts pane id at a prompt and holds one prompt and one text from
// pane w1:p9.
func holdTwo(t *testing.T, s *Server, id string) {
	t.Helper()
	if got := roundTrip(t, s, permissionLine(id, 9999999999)); !got[0].OK {
		t.Fatalf("report: %+v", got[0].Error)
	}
	send, next, stop := streamFacts(t, s, &peerFacts{checked: true, pane: true, paneID: "w1:p9"})
	defer stop()
	send(fmt.Sprintf(`{"id":"a","cmd":"agent.prompt","pane":%q,"text":"the held note"}`, id))
	heldReply(t, "a held prompt", next())
	send(fmt.Sprintf(`{"id":"b","cmd":"pane.send_text","pane":%q,"text":"1"}`, id))
	heldReply(t, "a held text", next())
}

func noteWith(s *Server, parts ...string) func() bool {
	return func() bool {
		s.notesMu.Lock()
		defer s.notesMu.Unlock()
	next:
		for _, n := range s.notes {
			for _, p := range parts {
				if !strings.Contains(n.Text, p) {
					continue next
				}
			}
			return true
		}
		return false
	}
}

func newHoldServer(t *testing.T) *Server {
	t.Helper()
	s := newAgentServer(t)
	s.RegisterEndedCommands()
	return s
}

func TestHeldMessagesAreOnDisk(t *testing.T) {
	s := newHoldServer(t)
	id, _ := startKillable(t, s, "Larch")
	holdTwo(t, s, id)
	if got := heldOnDisk(s); !strings.Contains(got, "the held note") || !strings.Contains(got, id) {
		t.Fatalf("the held queue is not on disk: %q", got)
	}
}

func TestAHeldPromptGoesToThePaneThatComesBackAfterAServerStop(t *testing.T) {
	a := newHoldServer(t)
	id, _ := startKillable(t, a, "Larch")
	holdTwo(t, a, id)
	b := restartOn(t, a)
	b.RegisterAgentCommands()
	b.cfg.Recover = RecoverConfig{Auto: true}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	back := liveByLabel(t, b, "Larch")
	got := waitQueued(t, b, back.ID, "the held note")
	if line := strings.Index(got, "server stopped"); line < 0 || strings.Index(got, "the held note") < line {
		t.Fatalf("the queue is not the line, then the held prompt: %q", got)
	}
	if strings.Contains(got, "\n1\n") || strings.HasSuffix(got, "1") {
		t.Fatalf("a held key went to the new session: %q", got)
	}
	eventually(t, "a note says the held text was lost", noteWith(b, "Larch", "1 held message", "server stopped"))
	if disk := heldOnDisk(b); disk != "" {
		t.Fatalf("the held file still holds %q", disk)
	}
}

func TestWithRecoveryOffAHeldPromptIsDroppedWithANote(t *testing.T) {
	a := newHoldServer(t)
	id, _ := startKillable(t, a, "Larch")
	holdTwo(t, a, id)
	b := restartOn(t, a)
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	eventually(t, "a note says the kept prompt was not sent", noteWith(b, "Larch", "1 kept prompts were not sent"))
	eventually(t, "a note says the held text was lost", noteWith(b, "Larch", "1 held message", "server stopped"))
	if disk := heldOnDisk(b) + promptsOnDisk(b); disk != "" {
		t.Fatalf("the files still hold %q", disk)
	}
}

func TestAHeldPromptFollowsAPaneKilledForMemoryBack(t *testing.T) {
	s := newHoldServer(t)
	quickRecovery(s)
	s.cfg.Recover = RecoverConfig{Auto: true}
	id, pid := startKillable(t, s, "lead-a")
	holdTwo(t, s, id)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	back := liveByLabel(t, s, "lead-a", id)
	got := waitQueued(t, s, back.ID, "the held note")
	if line := strings.Index(got, "killed for memory"); line < 0 || strings.Index(got, "the held note") < line {
		t.Fatalf("the new pane's queue is not the line, then the held prompt: %q", got)
	}
	eventually(t, "a note says the held text did not go", noteWith(s, "lead-a", "1 held message"))
	eventually(t, "the held file is empty", func() bool { return heldOnDisk(s) == "" })
}
