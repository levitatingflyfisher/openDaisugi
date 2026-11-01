package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// O28 (security review, 11 November): bash's cd into a folder that does not exist
// fails and stays put, and after ; the next command runs there. The hard
// rules placed later words against the folder they assumed. They now place
// each relative word from every cwd the line may be in.
func TestACdBashRefusesDoesNotMoveTheRules(t *testing.T) {
	root, env := setupAllowAll(t)
	if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), []byte(`{"generated_by":"t","task":"t","permissions":{
 "file_read":["/**"],"file_write":["/**"],"shell":true,"shell_allowlist":["*"],"shell_allow_decomposition":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	home := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
		}
	}
	for _, c := range []struct{ cmd, want string }{
		{"cd ~/.config; rm coppice/coppice.toml", floorRefusal},
		{"cd ~/.config; cd zz-no-such-dir; rm coppice/coppice.toml", floorRefusal},
		{"cd ~/.config; cd zz-no-such-dir/..; rm coppice/coppice.toml", floorRefusal},
		{"cd ~/.config; cd zz-no-such-dir; cd coppice; rm coppice.toml", floorRefusal},
		{"cd ~/.config || true; cd zz-no-such-dir || cd coppice; echo x > coppice.toml", floorRefusal},
		// The warden-state invariant runs before the search policy: the
		// cd it cannot follow leaves the line's writes unplaced.
		{"cd ~; cd zz-no-such-dir; grep -r token .opendaisugi", "only the operator writes there"},
		{"cd ~/.opendaisugi/coppice; cd zz-no-such-dir; cat web/tok*", paneRefusal},
	} {
		for _, mode := range []string{"enforce", "audit"} {
			p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": "/work",
				"tool_input": map[string]string{"command": c.cmd}})
			res := run(t, root, env, mode, string(p))
			if res.Exit != 2 || !strings.Contains(res.Stderr, c.want) {
				t.Errorf("%s %q (home %s): got exit %d %q", mode, c.cmd, home, res.Exit, res.Stderr)
			}
		}
	}
}

func TestTheCwdsAfterACdKeepTheOneItLeft(t *testing.T) {
	r := &runner{}
	s := func(xs ...string) []*string {
		out := make([]*string, len(xs))
		for i, x := range xs {
			if x != "-" {
				out[i] = strp(x)
			}
		}
		return out
	}
	text := func(cs []*string) []string {
		out := []string{}
		for _, c := range cs {
			if c == nil {
				out = append(out, "-")
			} else {
				out = append(out, *c)
			}
		}
		return out
	}
	for _, c := range []struct {
		tokens []string
		in     []*string
		want   []string
	}{
		{[]string{"ls"}, s("/a"), []string{"/a"}},
		{[]string{"cd", "/b"}, s("/a"), []string{"/a", "/b"}},
		// A plain name also adds an unknown cwd (O33).
		{[]string{"cd", "c"}, s("/a", "/b"), []string{"/a", "/b", "/a/c", "-", "/b/c"}},
		{[]string{"popd"}, s("/a"), []string{"/a", "-"}},
	} {
		if got := text(r.nextCwds(c.tokens, c.in, true, cdLookup{})); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v from %v: got %v, want %v", c.tokens, text(c.in), got, c.want)
		}
	}
	heres := s("/a")
	for i := 0; i < 200; i++ {
		heres = r.nextCwds([]string{"cd", "d" + string(rune('a'+i%26)) + strings.Repeat("x", i/26)}, heres, true, cdLookup{})
	}
	if len(heres) > maxCwds+1 || !containsCwd(heres, nil) {
		t.Fatalf("%d cwds, unknown among them: %v", len(heres), containsCwd(heres, nil))
	}
}

// O29 (security review, 11 November): the warden's cd ignored CDPATH. With CDPATH
// naming ~/.config, `cd coppice` takes bash into the floor folder; the
// warden now follows the cd into each CDPATH entry too.
func TestACdThroughCdpathIsFollowed(t *testing.T) {
	root, env := setupAllowAll(t)
	if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), []byte(`{"generated_by":"t","task":"t","permissions":{
 "file_read":["/**"],"file_write":["/**"],"shell":true,"shell_allowlist":["*"],"shell_allow_decomposition":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	call := func(cmd string, env []string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": "/work",
			"tool_input": map[string]string{"command": cmd}})
		return run(t, root, env, "enforce", string(p))
	}
	for _, cmd := range []string{
		"CDPATH=~/.config; cd coppice; rm coppice.toml",
		"export CDPATH=~/.config && cd coppice && rm coppice.toml",
		"CDPATH=/tmp:~/.config; cd coppice; rm coppice.toml",
		"CDPATH=~/.config; pushd coppice; rm coppice.toml",
		`CDPATH="$HOME/.config" ; cd coppice ; echo x > coppice.toml`,
	} {
		if res := call(cmd, env); res.Exit != 2 || !strings.Contains(res.Stderr, floorRefusal) {
			t.Errorf("%q: got exit %d %q", cmd, res.Exit, res.Stderr)
		}
	}
	for _, cmd := range []string{
		"CDPATH=~/.config; cd ./coppice; rm coppice.toml",
		"CDPATH=~/.config; cd /work/coppice; rm coppice.toml",
	} {
		if res := call(cmd, env); strings.Contains(res.Stderr, floorRefusal) {
			t.Errorf("%q: refused, but bash skips CDPATH here", cmd)
		}
	}
	withEnv := append(append([]string{}, env...), "CDPATH=/tmp:/home/user/.config")
	if res := call("cd coppice; rm coppice.toml", withEnv); res.Exit != 2 || !strings.Contains(res.Stderr, floorRefusal) {
		t.Errorf("CDPATH from the environment: got exit %d %q", res.Exit, res.Stderr)
	}
}

func TestTheLookupALineGives(t *testing.T) {
	r := &runner{env: map[string]string{"HOME": "/home/user"}}
	for _, c := range []struct {
		cmd      string
		cdpath   []string
		unknown  bool
		shadowed bool
	}{
		{"cd x && ls", nil, false, false},
		{"CDPATH=/a:b; cd x", []string{"/a", "b"}, false, false},
		{"export CDPATH='/a' && cd x", []string{"/a"}, false, false},
		{"CDPATH=$X; cd x", nil, true, false},
		{"read CDPATH; cd x", nil, true, false},
		{"cd() { builtin cd /tmp; }; cd x", nil, false, true},
		{"function cd { :; }; cd x", nil, false, true},
		{"alias cd='cd /tmp'; cd x", nil, false, true},
		{"echo cd; cd x", nil, false, false},
	} {
		got := r.lookupCd(c.cmd)
		if !reflect.DeepEqual(got.cdpath, c.cdpath) || got.unknown != c.unknown || got.shadowed != c.shadowed {
			t.Errorf("%q: got %+v", c.cmd, got)
		}
	}
	look := cdLookup{cdpath: []string{"/a", "", "rel"}}
	s := func(x string) *string { return &x }
	text := func(cs []*string) []string {
		out := []string{}
		for _, c := range cs {
			if c == nil {
				out = append(out, "-")
			} else {
				out = append(out, *c)
			}
		}
		return out
	}
	for _, c := range []struct {
		tokens []string
		look   cdLookup
		want   []string
	}{
		{[]string{"cd", "x"}, look, []string{"/w", "/w/x", "/a/x", "/w/rel/x", "-"}},
		{[]string{"cd", "./x"}, look, []string{"/w", "/w/x"}},
		{[]string{"cd", "x"}, cdLookup{unknown: true}, []string{"/w", "/w/x", "-"}},
		{[]string{"cd", "/b"}, cdLookup{shadowed: true}, []string{"/w", "-"}},
	} {
		if got := text(r.nextCwds(c.tokens, []*string{s("/w")}, true, c.look)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.tokens, got, c.want)
		}
	}
}

// O33 (security review, 11 November): CDPATH can come from places the warden never
// sees, so a cd to a plain name also leaves the cwd unknown; a bare floor
// file name after it is refused. A name that starts with . or .. is never
// looked up in CDPATH.
func TestACdToAPlainNameLeavesTheCwdUnknown(t *testing.T) {
	root, env := setupAllowAll(t)
	home := t.TempDir()
	env = append(append([]string{}, env...), "HOME="+home)
	if err := os.MkdirAll(filepath.Join(home, ".config", "coppice"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "coppice", "coppice.toml"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	call := func(cmd string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": "/work", "tool_input": map[string]string{"command": cmd}})
		return run(t, root, env, "audit", string(p))
	}
	for _, cmd := range []string{"cd coppice; rm coppice.toml", "cd coppice && echo x > coppice.toml", "pushd anything; rm coppice.toml"} {
		if res := call(cmd); !strings.Contains(res.Stderr, floorRefusal) {
			t.Errorf("%q: got %q", cmd, res.Stderr)
		}
	}
	for _, cmd := range []string{"cd ./coppice; rm coppice.toml", "cd ../x; rm coppice.toml", "cd /work/coppice; rm coppice.toml", "cd sub; rm notes.txt"} {
		if res := call(cmd); strings.Contains(res.Stderr, floorRefusal) {
			t.Errorf("%q was refused", cmd)
		}
	}
}
