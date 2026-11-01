package server

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// chunkStub is a program called name that puts its terminal in raw mode and
// writes each read of its input to out as one line of hex, after a first
// line that says ready. So a test sees which bytes reached the program in
// one write and which in two.
func chunkStub(t *testing.T, name string) (prog, out string) {
	t.Helper()
	dir := t.TempDir()
	out = filepath.Join(dir, "chunks.txt")
	prog = filepath.Join(dir, name)
	body := "#!/bin/sh\nstty raw -echo\necho ready >> " + out + "\n" +
		"while :; do\n" +
		"  c=$(dd bs=4096 count=1 2>/dev/null | od -An -v -tx1 | tr -d ' \\n')\n" +
		"  [ -n \"$c\" ] || exit 0\n" +
		"  echo \"$c\" >> " + out + "\n" +
		"done\n"
	if err := os.WriteFile(prog, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return prog, out
}

// stubPane starts prog in a pty pane and waits until it reads its input.
// extra is more JSON for the request, such as a harness.
func stubPane(t *testing.T, s *Server, prog, out, extra string) string {
	t.Helper()
	req := fmt.Sprintf(`{"id":"1","cmd":"pane.create","cwd":%q,"kind":"pty","cmd_argv":[%q]%s}`, t.TempDir(), prog, extra)
	id := result(t, roundTrip(t, s, req)[0])["pane"].(string)
	waitFor(t, 5*time.Second, func() bool {
		b, _ := os.ReadFile(out)
		return strings.HasPrefix(string(b), "ready\n")
	})
	return id
}

// chunks is the reads the stub logged, once they hold n bytes in all.
func chunks(t *testing.T, out string, n int) []string {
	t.Helper()
	var got []string
	waitFor(t, 5*time.Second, func() bool {
		b, _ := os.ReadFile(out)
		got = strings.Fields(strings.TrimPrefix(string(b), "ready\n"))
		return len(strings.Join(got, "")) >= 2*n
	})
	return got
}

const helloHex, enterHex = "68656c6c6f", "0d"

// Hermes reads an Enter that follows other input by less than 50 ms as a
// line break of a paste, and after a second such Enter the message stays in
// its input (hermes_cli/cli_enter_burst.py at v0.23.0). pane send-text and
// then pane send-keys enter, one after the other, sent exactly that: the
// text and an Enter in one write, and a second Enter at once.
func TestAnEnterToAHermesPaneIsAKeyPressOfItsOwn(t *testing.T) {
	s := newEndedServer(t)
	prog, out := chunkStub(t, "hermes")
	id := stubPane(t, s, prog, out, "")
	start := time.Now()
	for _, req := range []string{
		`{"id":"2","cmd":"pane.send_text","pane":"` + id + `","text":"hello"}`,
		`{"id":"3","cmd":"pane.send_keys","pane":"` + id + `","keys":["enter"]}`,
	} {
		if r := roundTrip(t, s, req)[0]; !r.OK {
			t.Fatalf("%s: %+v", req, r)
		}
	}
	if took := time.Since(start); took < 2*pasteGap {
		t.Fatalf("the text and two Enters went in %v: each Enter waits %v after the write before it", took, pasteGap)
	}
	if got := chunks(t, out, 7); !slices.Equal(got, []string{helloHex, enterHex, enterHex}) {
		t.Fatalf("the pane read %q, want the text and each Enter on its own", got)
	}
}

// Every verb that types a line into a harness on a pty sends the Enter as
// a key press of its own, and says it sent the text and the Enter.
func TestEachVerbThatTypesALineSendsTheEnterOnItsOwn(t *testing.T) {
	for _, tc := range []struct{ name, extra, req string }{
		{"send_text to hermes", "", `"cmd":"pane.send_text","text":"hello"`},
		{"run to hermes", "", `"cmd":"pane.run","line":"hello"`},
		{"prompt to hermes", "", `"cmd":"agent.prompt","text":"hello"`},
		{"send_text to a harness", `,"harness":"claude"`, `"cmd":"pane.send_text","text":"hello"`},
		{"keys to a harness", `,"harness":"claude"`, `"cmd":"pane.send_keys","keys":["h","e","l","l","o","enter"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newEndedServer(t)
			prog, out := chunkStub(t, "hermes")
			id := stubPane(t, s, prog, out, tc.extra)
			r := roundTrip(t, s, `{"id":"2","pane":"`+id+`",`+tc.req+`}`)[0]
			if !r.OK {
				t.Fatalf("%+v", r)
			}
			if got := chunks(t, out, 6); !slices.Equal(got, []string{helloHex, enterHex}) {
				t.Fatalf("the pane read %q, want the text and then the Enter", got)
			}
			if tc.req == `"cmd":"pane.send_text","text":"hello"` {
				if sent := result(t, r)["sent"]; sent != float64(6) {
					t.Fatalf("sent = %v, want 6", sent)
				}
			}
		})
	}
}

// A pane with no harness is a shell or a plain program: a line and its
// Enter still go in one write, with no wait.
func TestALineToAPlainPaneStillGoesInOneWrite(t *testing.T) {
	s := newEndedServer(t)
	prog, out := chunkStub(t, "plain")
	id := stubPane(t, s, prog, out, "")
	if r := roundTrip(t, s, `{"id":"2","cmd":"pane.send_text","pane":"`+id+`","text":"hello"}`)[0]; !r.OK {
		t.Fatalf("%+v", r)
	}
	if got := chunks(t, out, 6); !slices.Equal(got, []string{helloHex + enterHex}) {
		t.Fatalf("the pane read %q, want the line and its Enter in one write", got)
	}
}
