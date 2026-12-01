package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDeprecationNoticePrintsMergedCommand(t *testing.T) {
	var outBuf, errBuf bytes.Buffer
	code := run(nil, &outBuf, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit 1, got %d", code)
	}
	got := errBuf.String()
	if !strings.Contains(got, "coppice-cockpit is merged into 'coppice web serve'") {
		t.Fatalf("missing deprecation notice, got %q", got)
	}
	if !strings.Contains(got, "coppice web") {
		t.Fatalf("missing replacement command hint, got %q", got)
	}
}

func TestHelpExitsZeroAndPointsToCoppiceWeb(t *testing.T) {
	for _, flag := range []string{"-h", "--help", "help"} {
		var outBuf, errBuf bytes.Buffer
		code := run([]string{flag}, &outBuf, &errBuf)
		if code != 0 {
			t.Fatalf("%s: expected exit 0, got %d", flag, code)
		}
		if !strings.Contains(outBuf.String(), "coppice web serve") {
			t.Fatalf("%s: expected replacement usage, got %q", flag, outBuf.String())
		}
	}
}
