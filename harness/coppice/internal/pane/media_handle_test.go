package pane

import (
	"strings"
	"testing"
)

func TestIsMediaHandle(t *testing.T) {
	good := MediaHandlePrefix + strings.Repeat("0f", 32)
	if !IsMediaHandle(good) {
		t.Fatalf("%q refused", good)
	}
	for _, bad := range []string{
		"", "/etc/passwd", "scan.jpg", MediaHandlePrefix,
		MediaHandlePrefix + strings.Repeat("F", 64),
		MediaHandlePrefix + strings.Repeat("a", 65),
		MediaHandlePrefix + "../" + strings.Repeat("a", 61),
		" " + good, good + " ", "MEDIA://sha256:" + strings.Repeat("a", 64),
	} {
		if IsMediaHandle(bad) {
			t.Fatalf("%q taken as a media handle", bad)
		}
	}
}
