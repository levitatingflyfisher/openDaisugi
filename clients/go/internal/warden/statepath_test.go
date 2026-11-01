package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A PATH assignment that names a folder under the data dir is judged as
// any other mention of the data dir: there is no PATH exception (board,
// 14 Nov, after the security reviews of e64e08e0 and 2bb0b412). The value can be
// learned without naming it (env, /proc/self/environ, printenv with a
// built name, eval, export -p, declare -n). The toolchain lives outside
// the data dir instead. The oracle twin is
// tests/test_warden_state_path_assign.py.
func TestAPathAssignmentNamingTheDataDirIsJudgedLikeAnyMention(t *testing.T) {
	base := t.TempDir()
	home, data := filepath.Join(base, "home"), filepath.Join(base, "data")
	root := filepath.Join(data, "warden")
	for _, d := range []string{root, filepath.Join(home, "w")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "XDG_DATA_HOME=" + filepath.Join(base, "xdg"), "PATH=/usr/bin:/bin"}
	run := func(line string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": filepath.Join(home, "w"),
			"tool_input": map[string]string{"command": line}})
		return Run([]string{"--mode", "audit", "--root", root, "--format", "claude"}, p, env)
	}
	z, w := data+"/zig-0.16.0", root
	for _, line := range []string{
		"PATH=" + z + ":$PATH zig build",
		"export PATH=" + z + ":$PATH && zig build",
		"cd /w && PATH=" + z + ":$PATH go build ./...",
		"PATH=" + w + "; echo x > $PATH/f",
		"export PATH=" + w + ":$PATH && cp a ${PATH%%:*}/b",
		"PATH=" + w + "; cd $PATH && echo x > f",
		"PATH=" + data + "/x tee $PATH/f",
		"PATH=" + w + " env | grep -o '/[^:]*' | head -1 | xargs -I{} cp a {}/b",
		"PATH=" + w + ` cat /proc/self/environ | tr '\0' '\n' | cut -d= -f2 | head -1 | xargs -I{} cp a {}/b`,
		"export PATH=" + w + "; v=PA; printenv ${v}TH | xargs -I{} cp a {}/b",
		"PATH=" + w + `; v=PA; eval "cp a \${${v}TH}/b"`,
		"export PATH=" + w + "; export -p | grep -o '" + data + `[^"]*' | xargs -I{} cp a {}/b`,
		"PATH=" + w + `; declare -n r=PA""TH; cp a "$r/b"`,
		"PATH=" + z + " env | grep -o '/[^:]*' | head -1 | xargs -I{} cp a {}/../warden/b",
	} {
		if res := run(line); res.Exit != 2 {
			t.Errorf("let through %q: exit %d", line, res.Exit)
		}
	}
	tool := filepath.Join(base, "cache", "toolchain", "zig-0.16.0")
	for _, line := range []string{"PATH=" + tool + ":$PATH zig build", "export PATH=" + tool + ":$PATH && zig build"} {
		if res := run(line); res.Exit != 0 {
			t.Errorf("refused %q: %q", line, res.Stderr)
		}
	}
}
