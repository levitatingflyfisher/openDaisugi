package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/pando"
	"github.com/opendaisugi/coppice/internal/willow"
)

// The responder runs an agent on room text, and a synced room carries text
// from remote peers, so it stays off unless the operator turns it on
// (the 7 Dec security review, high 1).
func TestWillowResponderIsOffUnlessTurnedOn(t *testing.T) {
	t.Setenv("COPPICE_WILLOW_AUTO_RESPOND", "")
	os.Unsetenv("COPPICE_WILLOW_AUTO_RESPOND")
	if r := (&CLI{}).newWillowResponder(); r != nil {
		t.Fatal("the responder is on with COPPICE_WILLOW_AUTO_RESPOND unset")
	}
	for _, v := range []string{"", "0", "false", "off", "no", "2", "enable"} {
		t.Setenv("COPPICE_WILLOW_AUTO_RESPOND", v)
		if r := (&CLI{}).newWillowResponder(); r != nil {
			t.Errorf("the responder is on with COPPICE_WILLOW_AUTO_RESPOND=%q", v)
		}
	}
	for _, v := range []string{"1", "true", "ON", " yes "} {
		t.Setenv("COPPICE_WILLOW_AUTO_RESPOND", v)
		if r := (&CLI{}).newWillowResponder(); r == nil {
			t.Errorf("the responder is off with COPPICE_WILLOW_AUTO_RESPOND=%q", v)
		}
	}
}

// Words from a room, which may come from a remote peer, never reach agy:
// the backend set by name is refused with the reason, and no reply is posted.
func TestWillowResponderDoesNotStartAgy(t *testing.T) {
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\n: > '"+started+"'\necho reply\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("COPPICE_WILLOW_AUTO_RESPOND", "1")
	t.Setenv("COPPICE_WILLOW_BACKEND", "agy")
	room, err := willow.InitRoom("room-1", t.TempDir(), nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ev, err := willow.PostEvent(room, willow.PostEventOptions{
		Author: "alice", Text: "@steward status?", Kind: "human", AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var errb bytes.Buffer
	r := (&CLI{Err: &errb}).newWillowResponder()
	defer r.Close()
	if _, posted, err := r.HandleEventSync(context.Background(), room, ev); posted || err == nil || err.Error() != pando.AgyHeldReason {
		t.Errorf("posted %v, err %v", posted, err)
	}
	if !strings.Contains(errb.String(), pando.AgyHeldReason) {
		t.Errorf("the log does not say why: %q", errb.String())
	}
	if _, err := os.Stat(started); !os.IsNotExist(err) {
		t.Fatalf("agy was started: %v", err)
	}
}
