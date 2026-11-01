package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"daisugi-verify/internal/fence"
)

// The sandbox in front of the fence (the pane sandbox plan, 14 Nov 2026).
// `daisugi fence --sandbox` does everything the fence does outside: the
// plan, the private temp dir, the resident warden and the fence-run record
// for its own pid. Then it execs bwrap, which keeps that pid, so the record
// names the process its caller started and every process inside descends
// from it on the host. bwrap binds only the plan's paths and runs
// `daisugi fence --inside-sandbox FILE`, which applies the same rules with
// Landlock and execs the harness.

// sandboxPlan is what the outer half hands the inner one, in the private
// temp dir (read and write for the pane, so the inner half removes it).
type sandboxPlan struct {
	Rules   []fence.Rule `json:"rules"`
	Secrets []string     `json:"secrets"`
	State   []string     `json:"state"`
}

const sandboxPlanName = ".fence-sandbox.json"

func (e *Env) sandboxExec(in fence.Input, plan fence.Output, weakIPC bool, keep []int, self, exe string,
	argv, environ []string) error {
	return e.sandboxStart(in, plan, weakIPC, keep, self, exe, argv, environ, false)
}

// sandboxExecFD is sandboxExec for a command started while the pane runs
// (fence --plan-from FILE -- CMD): the inner plan goes to the sandbox on an
// inherited descriptor of an unlinked file, never as a file in the pane's
// temp dir, where the live pane could swap it before the inner fence reads
// it.
func (e *Env) sandboxExecFD(in fence.Input, plan fence.Output, weakIPC bool, keep []int, self, exe string,
	argv, environ []string) error {
	return e.sandboxStart(in, plan, weakIPC, keep, self, exe, argv, environ, true)
}

func (e *Env) sandboxStart(in fence.Input, plan fence.Output, weakIPC bool, keep []int, self, exe string,
	argv, environ []string, viaFD bool) error {
	bwrap := fence.BwrapPath
	if err := sandboxReady(); err != nil {
		e.errf("daisugi fence: not starting the sandbox: %v.\n", err)
		return exit(1)
	}
	if in.Tmpdir == "" || self == "" {
		e.errf("daisugi fence: not starting: the sandbox needs the fence's private temp dir and its own path.\n")
		return exit(1)
	}
	// bwrap mounts a tmpfs on each coppice secret dir it hides: each must
	// exist, or bwrap cannot start.
	if err := fence.EnsureHidden(fence.CoppiceHidden(plan.Rules, in)); err != nil {
		e.errf("daisugi fence: not starting: cannot make a dir the sandbox hides: %v\n", err)
		return exit(1)
	}
	// bwrap binds the workspace's harness config folders (.claude, .codex,
	// .agents, .agent, .gemini) read-only: a missing one is made here,
	// outside the sandbox, so the pane cannot make it writable itself.
	// If it cannot be made, bwrap's strict bind fails and nothing starts.
	if err := fence.EnsureHidden(fence.SandboxReadOnly(plan.Rules, in)); err != nil {
		e.errf("daisugi fence: not starting: cannot make a workspace config folder: %v\n", err)
		return exit(1)
	}
	secrets, state := fence.NewGuard(in).Lists()
	// The inner fence also grants each private dir, on the sandbox's tmpfs.
	body, _ := json.Marshal(sandboxPlan{Rules: fence.SandboxRules(plan), Secrets: secrets, State: state})
	file := filepath.Join(in.Tmpdir, sandboxPlanName)
	inherit := keep
	if viaFD {
		fd, err := unlinkedFile(body)
		if err != nil {
			e.errf("daisugi fence: not starting: cannot write the sandbox's plan: %v\n", err)
			return exit(1)
		}
		file = "/proc/self/fd/" + strconv.Itoa(fd)
		inherit = append(append([]int{}, keep...), fd)
	} else if err := os.WriteFile(file, body, 0o600); err != nil {
		e.errf("daisugi fence: not starting: cannot write the sandbox's plan: %v\n", err)
		return exit(1)
	}
	if err := fence.CloseInherited(inherit); err != nil {
		e.errf("daisugi fence: not starting: %v\n", err)
		return exit(1)
	}
	// The seccomp filter goes to bwrap on a pipe it inherits: written and
	// closed here, read by bwrap before it starts the command.
	prog, err := fence.SeccompProgram()
	if err != nil {
		e.errf("daisugi fence: not starting: %v.\n", err)
		return exit(1)
	}
	var p [2]int
	if err := syscall.Pipe2(p[:], 0); err != nil {
		e.errf("daisugi fence: not starting: the seccomp pipe: %v\n", err)
		return exit(1)
	}
	if _, err := syscall.Write(p[1], prog); err != nil {
		e.errf("daisugi fence: not starting: the seccomp pipe: %v\n", err)
		return exit(1)
	}
	_ = syscall.Close(p[1])
	args := append([]string{bwrap}, fence.Sandbox(plan, in)...)
	args = append(args, "--seccomp", strconv.Itoa(p[0]))
	args = append(args, "--", self, "fence", "--inside-sandbox", file)
	if weakIPC {
		args = append(args, "--allow-weak-ipc")
	}
	for _, fd := range keep {
		args = append(args, "--keep-fd", strconv.Itoa(fd))
	}
	args = append(args, "--", exe)
	args = append(args, argv[1:]...)
	xerr := syscall.Exec(bwrap, args, environ)
	e.errf("daisugi fence: cannot start the sandbox: %v\n", xerr)
	return exit(126)
}

// unlinkedFile is a descriptor of a file that holds body and has no name:
// made in a private folder of this process's temp dir, outside every
// fence, then unlinked with its folder.
func unlinkedFile(body []byte) (int, error) {
	dir, err := os.MkdirTemp("", "daisugi-fence-")
	if err != nil {
		return -1, err
	}
	defer os.RemoveAll(dir)
	f, err := os.OpenFile(filepath.Join(dir, "plan.json"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return -1, err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return -1, err
	}
	fd, err := syscall.Dup(int(f.Fd()))
	f.Close()
	return fd, err
}

// fenceInside is the inner half: apply the outer half's rules with
// Landlock, and exec the harness. It writes no record and starts nothing.
func (e *Env) fenceInside(file string, weakIPC bool, keep []int, cmd []string) error {
	body, err := os.ReadFile(file)
	_ = os.Remove(file)
	var p sandboxPlan
	if err == nil {
		err = json.Unmarshal(body, &p)
	}
	if err != nil || len(cmd) == 0 {
		e.errf("daisugi fence: not starting: the sandbox's plan is missing or unreadable.\n")
		return exit(1)
	}
	_, xerr := fence.Exec(p.Rules, weakIPC, fence.GuardFrom(p.Secrets, p.State), keep, cmd[0], cmd, e.Environ)
	var ref *fence.ErrRefused
	if errors.As(xerr, &ref) {
		e.errf("daisugi fence: not starting: %s\n", ref.Why)
		return exit(1)
	}
	e.errf("daisugi fence: cannot start %s: %v\n", cmd[0], xerr)
	return exit(126)
}

// sandboxReady is nil when the system's bwrap is root's and the kernel
// refuses TIOCSTI: what every sandbox start checks first.
func sandboxReady() error {
	if err := fence.TrustedBinary(fence.BwrapPath); err != nil {
		return fmt.Errorf("bwrap must be %s, owned by root: %v", fence.BwrapPath, err)
	}
	return fence.TypingClosed()
}

// sandboxProbe answers whether a sandbox can start here: the system's
// bwrap, a kernel that refuses TIOCSTI, and an unprivileged user and PID
// namespace bwrap can make.
func (e *Env) sandboxProbe() error {
	if err := sandboxReady(); err != nil {
		e.out("sandbox: unavailable: %s\n", firstLine(err.Error()))
		return exit(1)
	}
	c := exec.Command(fence.BwrapPath, "--unshare-user", "--unshare-pid", "--disable-userns", "--die-with-parent",
		"--ro-bind", "/", "/", "--proc", "/proc", "--dev", "/dev", "--", "/bin/true")
	if out, err := c.CombinedOutput(); err != nil {
		msg := string(out)
		if msg == "" {
			msg = err.Error()
		}
		e.out("sandbox: unavailable: %s\n", firstLine(msg))
		return exit(1)
	}
	e.out("sandbox: ok\n")
	return nil
}
