package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// O43 follow-up, as the oracle's test_the_status_commands_give_the_floor_notice:
// the status commands give the floor's notice, warden on or off, but only
// where coppice is in use (a coppice.toml exists).
func TestTheStatusCommandsGiveTheFloorNotice(t *testing.T) {
	const off, offOff, autoOff = unconfinedLine, unconfinedLineOff, unconfinedLineWardenOff
	cases := []struct {
		name   string
		config *string
		armed  bool
		want   string
	}{
		{"off, warden on", ptr(`fence = "off"` + "\n"), true, off},
		{"off, warden off", ptr(`fence = "off"` + "\n"), false, offOff},
		{"auto, warden off", ptr(`fence = "auto"` + "\n"), false, autoOff},
		{"unset, warden off", ptr(""), false, autoOff},
		{"auto, warden on", ptr(`fence = "auto"` + "\n"), true, ""},
		{"on, warden off", ptr(`fence = "on"` + "\n"), false, ""},
		{"no coppice, warden off", nil, false, ""},
		{"no coppice, warden on", nil, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			data := filepath.Join(home, "data")
			root := filepath.Join(data, "warden")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if c.armed {
				if err := os.Mkdir(filepath.Join(root, "envelopes"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if c.config != nil {
				dir := filepath.Join(home, ".config", "coppice")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "coppice.toml"), []byte(*c.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{
				{"warden", "status", "--root", root},
				{"status", "--data-dir", data},
			} {
				_, out, _ := run(t, home, "", args...)
				n := strings.Count(out, "Files are not confined")
				if c.want == "" && n != 0 {
					t.Errorf("%v: a notice where none is due:\n%s", args, out)
				}
				if c.want != "" && (n != 1 || !strings.Contains(out, c.want)) {
					t.Errorf("%v: want %q once:\n%s", args, c.want, out)
				}
			}
			_, out, _ := run(t, home, "", "warden", "status", "--root", root, "--json")
			var body map[string]any
			if err := json.Unmarshal([]byte(strings.SplitN(out, "\n", 2)[0]), &body); err != nil {
				t.Fatalf("warden status --json: %v: %q", err, out)
			}
			if got := body["unconfined"] == true; got != (c.want != "") {
				t.Errorf("unconfined = %v, want %v", got, c.want != "")
			}
		})
	}
}

func ptr(s string) *string { return &s }

// Security Low on 003217b3, as the oracle's test_the_fence_mode_is_read_as_toml:
// the mode is read as TOML, as coppice reads it, and a form or value that
// cannot be told prints a line of its own, never nothing.
func TestTheFenceModeIsReadAsTOML(t *testing.T) {
	cases := []struct {
		text  string
		armed bool
		want  string
	}{
		{`"fence" = "off"` + "\n", true, unconfinedLine},
		{"fence = 'off' # mine\n", false, unconfinedLineOff},
		{"[ui]\nfence = \"off\"\n", true, ""},
		{`fence = "maybe"` + "\n", true, unconfinedLineUnknown},
		{"fence = 3\n", false, unconfinedLineUnknown},
		{"fence = \n", true, unconfinedLineUnknown},
	}
	for _, c := range cases {
		home := t.TempDir()
		root := filepath.Join(home, "data", "warden")
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if c.armed {
			if err := os.Mkdir(filepath.Join(root, "envelopes"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		dir := filepath.Join(home, ".config", "coppice")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "coppice.toml"), []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, out, _ := run(t, home, "", "warden", "status", "--root", root)
		n := strings.Count(out, "Files are not confined") + strings.Count(out, "Cannot tell whether files are confined")
		if c.want == "" && n != 0 {
			t.Errorf("%q: a notice where none is due:\n%s", c.text, out)
		}
		if c.want != "" && (n != 1 || !strings.Contains(out, c.want)) {
			t.Errorf("%q: want %q once:\n%s", c.text, c.want, out)
		}
	}
}
