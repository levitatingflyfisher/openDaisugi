package tui

import (
	"testing"

	"github.com/opendaisugi/coppice/internal/config"
)

func stewardConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.Save(config.Config{Default: "pi", Harness: map[string]config.Harness{
		"pi": {Command: "sh", Args: []string{"-c", "echo ready; exec cat"}},
	}}); err != nil {
		t.Fatal(err)
	}
}

func TestTalkMessageFormatsServerReplyCleanly(t *testing.T) {
	if got := talkMessage(map[string]any{"label": "helper", "started": true}); got != "helper starts. Your words go once it is ready." {
		t.Fatalf("talkMessage started = %q", got)
	}
	if got := talkMessage(map[string]any{"label": "helper", "queued": float64(3)}); got != "Sent to helper. 3 messages queued." {
		t.Fatalf("talkMessage queued = %q", got)
	}
	if got := talkMessage(map[string]any{"label": "helper", "note": "custom note"}); got != "custom note" {
		t.Fatalf("talkMessage note = %q", got)
	}
}
