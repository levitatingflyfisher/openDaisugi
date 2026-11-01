package fence

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The sandbox in front of the fence (fence.sandbox in the oracle; the pane
// sandbox plan of 14 Nov 2026): bubblewrap gives the harness its own user,
// PID, IPC and UTS namespaces, a fresh /proc and /dev and an empty /tmp,
// and binds only the paths the plan grants. Landlock inside still applies
// each rule's exact mode; the binds make every other path not exist.

// SandboxHead is bwrap's arguments before the binds.
var SandboxHead = []string{
	"--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-cgroup-try",
	"--disable-userns", "--die-with-parent", "--cap-drop", "ALL",
	"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
}

// sandboxOwn are where the sandbox has its own: no rule under them is bound.
var sandboxOwn = []string{"/proc", "/dev"}

// SessionSocketDirs is fence.session_socket_dirs: Claude Code's session
// sockets. A pane that reached one could prompt another session, the
// steward's among them (security O40 class). The sandbox never binds a path
// in them, and hides them under an empty tmpfs when a wider bind covers
// them.
func SessionSocketDirs(env map[string]string) []string {
	dirs := []string{"/tmp/cc-socks"}
	if run := env["XDG_RUNTIME_DIR"]; strings.HasPrefix(run, "/") {
		dirs = append(dirs, norm(run+"/cc-socks"))
	}
	return dirs
}

// CoppiceHidden is fence.coppice_hidden: the coppice secret dirs the
// sandbox hides under an empty tmpfs, each one a bound rule covers when no
// covering rule reads it. A connect-only rule over a coppice dir is bound
// read-only, and the sandbox then shows nothing under it that Landlock
// would not let the pane read. (A socket grant names the socket file
// alone, so it binds nothing else.) A rule
// that reads it (an --allow that names a COPPICE_DATA_DIR) hides nothing,
// and an --allow that names a secret dir is bound on top of the tmpfs. A
// dir under one already hidden is not hidden again.
func CoppiceHidden(rules []Rule, in Input) []string {
	env := in.Env
	if env == nil {
		env = map[string]string{}
	}
	var out []string
	for _, c := range CoppiceDataDirs(env, Homes(in.Home, in.OtherHomes), in.StateExtra) {
	subs:
		for _, sub := range CoppiceSecretDirs {
			d := c + "/" + sub
			for _, h := range out {
				if covers(h, d) {
					continue subs
				}
			}
			covered := false
			for _, r := range rules {
				if !covers(r.Path, d) {
					continue
				}
				if r.Path == d || strings.Contains(modeRights[r.Mode], "r") {
					continue subs
				}
				covered = true
			}
			if covered {
				out = append(out, d)
			}
		}
	}
	return out
}

// EnsureHidden makes each dir the sandbox hides that is missing while its
// parent is there, private to the owner: bwrap cannot make a mount point
// inside a read-only bind, and would not start. An error means the sandbox
// must not start.
func EnsureHidden(dirs []string) error {
	for _, d := range dirs {
		if _, err := os.Lstat(d); err == nil {
			continue
		}
		if st, err := os.Stat(filepath.Dir(d)); err != nil || !st.IsDir() {
			continue
		}
		if err := os.Mkdir(d, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
	}
	return nil
}

// WorkspaceConfigDirs is fence.WORKSPACE_CONFIG_DIRS: the workspace's own
// harness config folders. A whole-tree rewrite in the read-write workspace
// (git checkout, tar, rsync) could bring in a settings file that turns the
// hooks off for the next session there, and the warden never sees that as
// a write. All harnesses' folders are guarded whatever the harness, since
// the next session in the folder may be another one.
var WorkspaceConfigDirs = []string{".claude", ".codex", ".agents", ".agent", ".gemini"}

// SandboxReadOnly is fence.sandbox_read_only: the workspace config folders
// the sandbox binds read-only, each one a read-write rule covers. The fence
// makes each that is missing before it starts bwrap (EnsureHidden), so the
// bind always has a mount point and a pane cannot make the folder itself.
func SandboxReadOnly(rules []Rule, in Input) []string {
	ws := norm(in.Workspace)
	var out []string
	for _, name := range WorkspaceConfigDirs {
		d := ws + "/" + name
		for _, r := range rules {
			if strings.HasPrefix(r.Mode, "rw") && covers(r.Path, d) {
				out = append(out, d)
				break
			}
		}
	}
	return out
}

// sandboxOp is one bwrap mount: a bind (kind 0) or a tmpfs (kind 1), put in
// order by depth, then path, then kind.
type sandboxOp struct {
	depth int
	path  string
	kind  int
	args  []string
}

// Sandbox is fence.sandbox: bwrap's arguments for a plan, before the
// command; nil when the plan has a refusal. Rules are bound parents first
// (by depth, then path), each at its own path: rw modes read-write, every
// other mode read-only. In the same order go the coppice secret dirs
// hidden under an empty tmpfs (CoppiceHidden) and each private dir, an
// empty tmpfs only the owner may enter; at the same path a tmpfs goes
// after the bind, on top of it. Last go the session socket tmpfs mounts
// and the workspace config folders, read-only (SandboxReadOnly).
func Sandbox(p Output, in Input) []string {
	if len(p.Refusals) > 0 {
		return nil
	}
	socks := SessionSocketDirs(in.Env)
	var rules []Rule
	for _, r := range p.Rules {
		skip := false
		for _, o := range sandboxOwn {
			skip = skip || covers(o, r.Path)
		}
		for _, d := range socks {
			skip = skip || covers(d, r.Path)
		}
		if !skip {
			rules = append(rules, r)
		}
	}
	var ops []sandboxOp
	for _, r := range rules {
		flag := "--ro-bind-try"
		if strings.HasPrefix(r.Mode, "rw") {
			flag = "--bind-try"
		}
		ops = append(ops, sandboxOp{strings.Count(r.Path, "/"), r.Path, 0, []string{flag, r.Path, r.Path}})
	}
	for _, d := range CoppiceHidden(rules, in) {
		ops = append(ops, sandboxOp{strings.Count(d, "/"), d, 1, []string{"--tmpfs", d}})
	}
	for _, d := range p.Private {
		ops = append(ops, sandboxOp{strings.Count(d, "/"), d, 1, []string{"--perms", "0700", "--tmpfs", d}})
	}
	sort.SliceStable(ops, func(i, j int) bool {
		a, b := ops[i], ops[j]
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		if a.path != b.path {
			return a.path < b.path
		}
		return a.kind < b.kind
	})
	args := append([]string(nil), SandboxHead...)
	for _, o := range ops {
		args = append(args, o.args...)
	}
	for _, d := range socks {
		for _, r := range rules {
			if covers(r.Path, d) {
				args = append(args, "--tmpfs", d)
				break
			}
		}
	}
	// Last, on top of every bind: --ro-bind, not -try, so a folder that is
	// gone at start stops bwrap instead of leaving the hole open.
	for _, d := range SandboxReadOnly(rules, in) {
		args = append(args, "--ro-bind", d, d)
	}
	return append(args, "--chdir", norm(in.Workspace))
}

// SandboxRules is fence.sandbox_rules: the rules the fence inside the
// sandbox applies, the plan's and read and write on each private dir.
// Landlock is applied inside bwrap, after the mounts, so that rule lands on
// the sandbox's own tmpfs.
func SandboxRules(p Output) []Rule {
	out := append([]Rule(nil), p.Rules...)
	for _, d := range p.Private {
		out = append(out, Rule{d, "rw"})
	}
	return out
}
