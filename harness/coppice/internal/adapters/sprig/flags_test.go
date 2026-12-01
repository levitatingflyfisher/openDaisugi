package sprig

import (
	"strings"
	"testing"
)

// sprig parses its flags with Go's flag package: one or two dashes, a
// value after "=" or in the next word, and the last value wins. The
// adapter reads and strips every such spelling, so the session it names
// is the one sprig uses.
func TestSessionFlagsReadEverySpellingSprigTakes(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		dir  string
		res  string
	}{
		{[]string{"-session-dir", "/d", "-resume", "r"}, "/d", "r"},
		{[]string{"-session-dir=/d", "--resume=r"}, "/d", "r"},
		{[]string{"--session-dir", "/mine", "-session-dir", "/victim", "-resume", "x", "--resume", "r"}, "/victim", "r"},
		{[]string{"--session-dir", "/d", "--", "-resume", "r"}, "/d", ""},
	} {
		if v, _ := flagValue(tc.argv, "session-dir"); v != tc.dir {
			t.Fatalf("%v: session-dir %q, want %q", tc.argv, v, tc.dir)
		}
		if v, _ := flagValue(tc.argv, "resume"); v != tc.res {
			t.Fatalf("%v: resume %q, want %q", tc.argv, v, tc.res)
		}
	}
	got := stripSessionFlags([]string{"-session-dir", "/v", "--warden", "-resume=r", "--session", "s",
		"-session-dir=/w", "--", "-resume", "x"})
	want := []string{"--warden", "--", "-resume", "x"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stripped %v, want %v", got, want)
	}
}

func TestTurnArgvAppendsAttachFlagsBeforeTask(t *testing.T) {
	p := &proc{
		sessionDir: t.TempDir(),
		sessionID:  "sess1",
		extraArgv:  []string{"--warden=off"},
	}
	h := "media://sha256:" + strings.Repeat("a", 64)
	argv, err := p.turnArgv("inspect image", h)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--attach "+h+" -- inspect image") {
		t.Fatalf("expected --attach before -- task, got: %s", joined)
	}
}

// A path never reaches sprig's --attach: sprig would read the file itself,
// outside its warden.
func TestTurnArgvRefusesAPathAttachment(t *testing.T) {
	p := &proc{sessionDir: t.TempDir(), sessionID: "sess1"}
	for _, bad := range []string{"/etc/passwd", "scan.jpg", " media://sha256:" + strings.Repeat("a", 64)} {
		if argv, err := p.turnArgv("describe", bad); err == nil {
			t.Fatalf("attachment %q gave argv %v, want an error", bad, argv)
		}
	}
}
