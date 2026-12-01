package cli

import (
	"os"
	"testing"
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
