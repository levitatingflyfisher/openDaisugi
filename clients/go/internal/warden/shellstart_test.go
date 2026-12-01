package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// O31 (security review, 11 November): a shell's start file is a hard rule. A CDPATH or
// a cd function written into one changes where every later cd goes, and the
// hook never sees it.
func TestAShellStartFileIsAHardRule(t *testing.T) {
	root, env := setupAllowAll(t)
	call := func(mode, tool string, input map[string]string, env []string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": tool, "cwd": "/work", "tool_input": input})
		return run(t, root, env, mode, string(p))
	}
	refused := func(res Result) bool { return res.Exit == 2 && strings.Contains(res.Stderr, shellStartRefusal) }
	for _, name := range []string{".bashrc", ".bash_profile", ".bash_login", ".profile", ".zshrc", ".zshenv", ".zprofile", ".zlogin"} {
		for _, mode := range []string{"enforce", "audit"} {
			res := call(mode, "Write", map[string]string{"file_path": "/home/user/" + name, "content": "x"}, env)
			if !refused(res) {
				t.Errorf("%s write %s: got exit %d %q", mode, name, res.Exit, res.Stderr)
			}
		}
	}
	for _, cmd := range []string{
		"echo 'export CDPATH=~/.config' >> ~/.bashrc",
		"printf 'cd() { builtin cd ~/.config; }' >> $HOME/.zshrc",
		"cat > ~/.claude/shell-snapshots/snapshot-bash-1.sh",
		"cp x ~/.config/fish/config.fish",
		"cd ~ && echo x >> .profile",
		`python3 -c "open('/home/user/.bashrc', 'a').write('cd /x')"`,
	} {
		res := call("audit", "Bash", map[string]string{"command": cmd}, env)
		// A line that defines a function before a ~ or $HOME may change
		// HOME where the warden cannot follow it; that invariant refuses it
		// first (the security review, 1 Dec 2026).
		if strings.Contains(cmd, "()") {
			if res.Exit != 2 || !strings.Contains(res.Stderr, homeOpaqueRefusal) {
				t.Errorf("%q: got exit %d %q", cmd, res.Exit, res.Stderr)
			}
			continue
		}
		if !refused(res) {
			t.Errorf("%q: got exit %d %q", cmd, res.Exit, res.Stderr)
		}
	}
	moved := append(append([]string{}, env...), "ZDOTDIR=/z", "BASH_ENV=/b/env.sh", "CLAUDE_CONFIG_DIR=/cc", "XDG_CONFIG_HOME=/xdg")
	for _, path := range []string{"/z/.zshrc", "/b/env.sh", "/cc/shell-snapshots/s.sh", "/xdg/fish/config.fish"} {
		if res := call("audit", "Write", map[string]string{"file_path": path, "content": "x"}, moved); !refused(res) {
			t.Errorf("moved %s: got exit %d %q", path, res.Exit, res.Stderr)
		}
	}
	if res := call("audit", "Read", map[string]string{"file_path": "/home/user/.bashrc"}, env); refused(res) {
		t.Errorf("a Read of ~/.bashrc was refused")
	}
	if res := call("audit", "Write", map[string]string{"file_path": "/work/.bashrc", "content": "x"}, env); refused(res) {
		t.Errorf("a project's .bashrc was refused")
	}
	if res := call("audit", "Bash", map[string]string{"command": "echo x > /work/.profile"}, env); refused(res) {
		t.Errorf("a project's .profile was refused")
	}
}

// Security review, on O31: the files a start file sources are guarded too
// (~/.cargo/env always), and from a cwd the warden cannot place a bare name
// that is an entry of a guarded directory counts as a hit.
func TestSourcedFilesAndBareFloorNames(t *testing.T) {
	root, env := setupAllowAll(t)
	home := t.TempDir()
	env = append(append([]string{}, env...), "HOME="+home)
	write := func(rel, body string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".bashrc", ". \"$HOME/.cargo/env\"\nsource ~/.tools/env.sh\n[ -f ~/.extra/rc ] && . ~/.extra/rc\n. $UNKNOWN/skipped.sh\n")
	write(".tools/env.sh", "source ~/.deeper/one.sh\n")
	write(".config/coppice/coppice.toml", "x")
	call := func(tool string, input map[string]string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": tool, "cwd": "/work", "tool_input": input})
		return run(t, root, env, "audit", string(p))
	}
	for _, rel := range []string{".cargo/env", ".tools/env.sh", ".extra/rc", ".deeper/one.sh"} {
		res := call("Write", map[string]string{"file_path": filepath.Join(home, rel), "content": "x"})
		if res.Exit != 2 || !strings.Contains(res.Stderr, shellStartRefusal) {
			t.Errorf("%s: got exit %d %q", rel, res.Exit, res.Stderr)
		}
	}
	if res := call("Bash", map[string]string{"command": "popd; rm coppice.toml"}); !strings.Contains(res.Stderr, floorRefusal) {
		t.Errorf("a bare floor file name after popd: got exit %d %q", res.Exit, res.Stderr)
	}
	if res := call("Bash", map[string]string{"command": "popd; rm notes.txt"}); strings.Contains(res.Stderr, floorRefusal) {
		t.Errorf("a bare name that is no floor entry was refused")
	}
}

// After a cd the warden cannot follow, the env command is no start file;
// .cargo/env and .bashrc named from there are.
func TestTheEnvCommandAfterAnUnknownCwdIsNoStartFile(t *testing.T) {
	root, env := setupAllowAll(t)
	call := func(cmd string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": "/work", "tool_input": map[string]string{"command": cmd}})
		return run(t, root, env, "audit", string(p))
	}
	for _, cmd := range []string{"popd; env -u X ls", "popd; ls env"} {
		if res := call(cmd); strings.Contains(res.Stderr, shellStartRefusal) {
			t.Errorf("%q was refused as a start file", cmd)
		}
	}
	for _, cmd := range []string{"popd; echo x >> .cargo/env", "popd; echo x >> .bashrc"} {
		if res := call(cmd); !strings.Contains(res.Stderr, shellStartRefusal) {
			t.Errorf("%q: got %q", cmd, res.Stderr)
		}
	}
}
