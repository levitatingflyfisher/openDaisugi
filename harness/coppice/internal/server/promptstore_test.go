package server

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func promptsOnDisk(s *Server) string {
	b, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, promptsFile))
	return string(b)
}

// The kill of 10 November lost six queued notes. A prompt that waits for
// a pane that is killed goes to the pane that comes back, after its line.
func TestAQueuedPromptFollowsAKilledPaneBack(t *testing.T) {
	s := newPaneServer(t)
	quickRecovery(s)
	s.RegisterEndedCommands()
	s.cfg.Recover = RecoverConfig{Auto: true}
	id, pid := startKillable(t, s, "lead-a")
	if _, err := s.submitPrompt(id, "note one", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.submitPrompt(id, "note two", "", nil); err != nil {
		t.Fatal(err)
	}
	if got := promptsOnDisk(s); !strings.Contains(got, "note one") || !strings.Contains(got, "note two") {
		t.Fatalf("the waiting prompts are not on disk: %q", got)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	back := liveByLabel(t, s, "lead-a", id)
	got := waitQueued(t, s, back.ID, "note two")
	line, one, two := strings.Index(got, "killed for memory"), strings.Index(got, "note one"), strings.Index(got, "note two")
	if line < 0 || one < line || two < one {
		t.Fatalf("the new pane's queue is not the line, then the notes in order: %q", got)
	}
	// The file now holds them under the new pane, once.
	if disk := promptsOnDisk(s); strings.Count(disk, "note one") != 1 || !strings.Contains(disk, back.ID) {
		t.Fatalf("the file after the return: %q", disk)
	}
}

func TestPromptsThatWaitedWhenTheServerStoppedGoToThePanesThatComeBack(t *testing.T) {
	a := newPaneServer(t)
	id, _ := startKillable(t, a, "Larch")
	if _, err := a.submitPrompt(id, "the 04:30 check", "", nil); err != nil {
		t.Fatal(err)
	}
	b := restartOn(t, a)
	// A server that closes must leave the file for the next one.
	if got := promptsOnDisk(b); !strings.Contains(got, "the 04:30 check") {
		t.Fatalf("the stop lost the waiting prompt: %q", got)
	}
	b.cfg.Recover = RecoverConfig{Auto: true}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	back := liveByLabel(t, b, "Larch")
	got := waitQueued(t, b, back.ID, "the 04:30 check")
	if line := strings.Index(got, "server stopped"); line < 0 || strings.Index(got, "the 04:30 check") < line {
		t.Fatalf("the queue is not the line, then the kept prompt: %q", got)
	}
}

func TestWithRecoveryOffKeptPromptsAreDroppedWithANoteAfterARestart(t *testing.T) {
	a := newPaneServer(t)
	id, _ := startKillable(t, a, "Larch")
	if _, err := a.submitPrompt(id, "a note", "", nil); err != nil {
		t.Fatal(err)
	}
	b := restartOn(t, a)
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	eventually(t, "a note says the kept prompt was not sent", func() bool {
		b.notesMu.Lock()
		defer b.notesMu.Unlock()
		for _, n := range b.notes {
			if strings.Contains(n.Text, "Larch") && strings.Contains(n.Text, "1 kept prompts were not sent") {
				return true
			}
		}
		return false
	})
	if got := promptsOnDisk(b); got != "" {
		t.Fatalf("the file still holds %q", got)
	}
}

func TestAPromptForAPaneThatExitsIsDroppedAndLeavesTheFile(t *testing.T) {
	s := newPaneServer(t)
	quickRecovery(s)
	s.cfg.Recover = RecoverConfig{Auto: true}
	dir := t.TempDir()
	stop := filepath.Join(dir, "stop")
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+dir+
		`","cmd_argv":["sh","-c","while [ ! -e `+stop+` ]; do sleep 0.05; done"],"kind":"pty","label":"done"}`)
	id := result(t, got[0])["pane"].(string)
	out, err := s.submitPrompt(id, "too late", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-out.done:
		if err == nil || err == errPromptParked {
			t.Fatalf("the prompt of a pane that exited got %v; want the drop", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt was never dropped")
	}
	eventually(t, "the file is gone", func() bool { return promptsOnDisk(s) == "" })
}
