package tui

import (
	"strings"
	"testing"
)

// bind decodes seq through readKey and returns the one action it binds to, or None.
func bind(t *testing.T, seq string) Action {
	t.Helper()
	ks, closed := readKey(feed(seq), seq[0])
	if closed {
		t.Fatalf("%q closed the keys", seq)
	}
	got := None
	for _, k := range ks {
		if a := Bind(k); a != None {
			got = a
		}
	}
	return got
}

func TestTheCalm2StateKeysMapAndPrintableCharsStayText(t *testing.T) {
	cases := map[string]Action{
		"\x0b":   ActPalette,
		"\x02":   ActSidebar,
		"\x0e":   ActNew,
		"\x07":   ActApprovals,
		"\x1b[Z": ActApprovals,
		"\x19":   ActApproveOnce,
		"\x14":   ActRawTerminal,
		"\x11":   ActDetach,
		"\x0c":   ActRedraw,
		"\x03":   ActInterrupt,
		"\x1b1":  ActQuickSwitch,
		"\x1b9":  ActQuickSwitch,
	}
	for seq, want := range cases {
		if got := bind(t, seq); got != want {
			t.Fatalf("%q -> %v, want %v", seq, got, want)
		}
	}
	// Every printable character goes straight to the active conversation composer.
	for _, b := range []byte("nNrjms 123456789qpcdxt?o0") {
		if a := bind(t, string(b)); a != None {
			t.Fatalf("%q must be composer text, got %v", b, a)
		}
	}
	for _, seq := range []string{"\x1b[A", "\x1b[B", "\x1b[<0;3;4M"} {
		if a := bind(t, seq); a != None {
			t.Fatalf("%q must not bind, got %v", seq, a)
		}
	}
}

func TestLoneEscIsUpAfterTheWait(t *testing.T) {
	if a := bind(t, "\x1b"); a != ActUp {
		t.Fatalf("a lone esc gave %v, want ActUp", a)
	}
}

func TestFooterComesFromTheTable(t *testing.T) {
	f := Keys()
	for _, b := range Table() {
		if !strings.Contains(f, b.Keys+" "+b.Help) {
			t.Fatalf("footer %q lacks %q", f, b.Keys+" "+b.Help)
		}
	}
	if len(Table()) != 6 {
		t.Fatalf("%d bindings, want 6", len(Table()))
	}
}

func TestEveryBindingInTheTableHasAnAction(t *testing.T) {
	seen := map[Action]bool{}
	for _, b := range Table() {
		if b.Action == None || b.Keys == "" || b.Help == "" {
			t.Fatalf("binding %+v is not whole", b)
		}
		if seen[b.Action] {
			t.Fatalf("action %v bound twice", b.Action)
		}
		seen[b.Action] = true
	}
}
