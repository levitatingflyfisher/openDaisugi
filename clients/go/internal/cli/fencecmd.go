package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/internal/fence"
	"daisugi-verify/internal/fenceruns"
	"daisugi-verify/internal/wardenroot"
)

const fenceHelp = `Usage: daisugi fence [OPTIONS] [--] COMMAND [ARGS]...

  Run any agent harness under a Landlock fence. The kernel then holds the
  line the warden only reads: the harness and every process it starts can
  read and write the workspace, the harness's own directory and the temp
  dir, read the system, and reach nothing else under HOME. ~/.ssh, ~/.aws,
  ~/.gnupg and the other secret directories stay shut, and the warden's own
  state is never writable.

  The temp dir is a private one on disk, made for this run: /tmp is not
  reachable. Unix sockets connect only in the warden root and at each
  coppice socket file; abstract sockets and signals stay inside the fence.
  The warden hook inside the fence asks the resident warden, which the fence
  starts outside it when the warden is on.

  The fence adds one exec and a few system calls at start and nothing per
  call. It refuses to start the harness when the kernel has no usable
  Landlock (Linux 6.2 or newer with landlock in lsm=), or a Landlock older
  than ABI 9 unless --allow-weak-ipc is given.

  The network is not limited in this version: Landlock limits ports, not
  hosts. A harness under the fence can still reach any host. Nor are
  chmod, chown and other metadata calls.

Options:
  --harness NAME           Whose own paths to allow: claude, codex, pi, opencode,
                           sprig, hermes, agy. Default: the command's name.
  --workspace DIR          The directory to read and write. Default: the current one.
  --allow PATH[:rw]        Also allow PATH, read only unless it ends in :rw. Repeatable.
                           Only --allow opens a secret directory. --allow /tmp:rw
                           keeps the shared /tmp as the temp dir.
  --workdir DIR            Also read and write DIR, checked like the workspace.
                           Repeatable.
  --envelope FILE          Read file_read and file_write from this envelope. Default:
                           the warden's default envelope.
  --warden-root DIR          The warden root, when it is not under the data dir.
  --tmpdir DIR             Use DIR (made 0700) as the private temp dir. The caller
                           removes it. Default: a new one under the data dir.
  --coppice-socket PATH    Let the harness connect to the socket file at PATH, and
                           nothing else in its directory. Repeatable.
  --keep-fd N              Keep descriptor N open in the harness. Repeatable.
  --plan-out FILE          Before the fence is applied, write the run's plan to FILE
                           (made new, mode 0600): the input, the rules, the argv, the
                           env, the workspace and whether it is sandboxed. If FILE
                           cannot be written, nothing starts.
  --plan-from FILE         Run COMMAND under exactly the plan in FILE, as --plan-out
                           wrote it: its rules, workspace, env and sandbox. FILE must
                           be this user's, mode 0600.
  --allow-weak-ipc         Fence the files only on a kernel before Landlock ABI 9.
  --sandbox                Also run COMMAND in a bubblewrap sandbox: only the paths
                           the fence grants exist inside, with its own /proc, /dev
                           and /tmp and its own process ids. Needs bwrap on PATH.
  --print                  Show the rules this would apply, and run nothing.
  --json                   With --print, write JSON.
  --no-fence               Run COMMAND with no fence.
  --help                   Show this message and exit.
`

// fenceCmd is `daisugi fence`. It reads no config and loads nothing it
// does not need: the cost of the fence is one exec.
func (e *Env) fenceCmd(args []string) error {
	var o fence.Options
	var print, asJSON, noFence, weakIPC, sandbox bool
	inside := ""
	var keep []int
	planFrom, planOut := "", ""
	i := 0
parse:
	for ; i < len(args); i++ {
		a := args[i]
		val := func() (string, error) {
			if k, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(k, "--") {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", &usageError{"Option '" + a + "' requires an argument."}
			}
			i++
			return args[i], nil
		}
		name, _, _ := strings.Cut(a, "=")
		var v string
		var err error
		switch name {
		case "--":
			i++
			break parse
		case "--help":
			e.out("%s", fenceHelp)
			return nil
		case "--print":
			print = true
		case "--json":
			asJSON = true
		case "--no-fence":
			noFence = true
		case "--allow-weak-ipc":
			weakIPC = true
		case "--sandbox":
			sandbox = true
		case "--sandbox-probe":
			// Hidden: can a sandbox start on this box? coppice asks once.
			return e.sandboxProbe()
		case "--harness", "--workspace", "--allow", "--envelope", "--warden-root", "--plan-from", "--plan-out",
			"--workdir", "--tmpdir", "--coppice-socket", "--keep-fd", "--spawn-warden", "--inside-sandbox":
			if v, err = val(); err != nil {
				return e.usage("fence", err)
			}
			switch name {
			case "--harness":
				o.Harness = v
			case "--workspace":
				o.Workspace = v
			case "--allow":
				o.Allow = append(o.Allow, v)
			case "--envelope":
				o.Envelope = v
			case "--warden-root":
				o.WardenRoot = v
			case "--plan-from":
				planFrom = v
			case "--plan-out":
				planOut = v
			case "--inside-sandbox":
				// Hidden: the second half of --sandbox, run by bwrap inside
				// the sandbox. It applies the plan the first half made.
				inside = v
			case "--spawn-warden":
				// Hidden: start `warden serve` in a session of its own, print
				// its pid and end, so the server's parent is not the harness.
				// Its captures root is fixed here, <root>/captures, sprig's
				// own default, so a fenced run's captures land (FN-R-32).
				e.out("%d\n", e.spawnWardenServer(v, wardenCapturesArgs(v)...))
				return nil
			case "--workdir":
				o.Workdirs = append(o.Workdirs, v)
			case "--tmpdir":
				o.Tmpdir = v
			case "--coppice-socket":
				o.Sockets = append(o.Sockets, v)
			case "--keep-fd":
				n, err := strconv.Atoi(v)
				if err != nil || n < 3 {
					return e.usage("fence", &usageError{"--keep-fd takes a descriptor number of 3 or more, not " + v + "."})
				}
				keep = append(keep, n)
			}
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				return e.usage("fence", &usageError{"No such option: " + a})
			}
			break parse
		}
	}
	o.Cmd = args[i:]

	if planOut != "" && (planFrom != "" || inside != "" || noFence || print) {
		return e.usage("fence", &usageError{"--plan-out writes the plan of a fenced run; it does not go with " +
			"--plan-from, --no-fence or --print."})
	}
	if planFrom != "" {
		if len(o.Cmd) > 0 {
			return e.fencePlanRun(planFrom, weakIPC, keep, o.Cmd)
		}
		return e.fencePlanFrom(planFrom)
	}
	if inside != "" {
		return e.fenceInside(inside, weakIPC, keep, o.Cmd)
	}
	if len(o.Cmd) == 0 && !print {
		return e.usage("fence", &usageError{"Missing command. Write: daisugi fence -- COMMAND [ARGS]"})
	}
	o.Environ = e.Environ
	cwd, err := os.Getwd()
	if err != nil {
		return e.refuse("fence", err)
	}
	o.Cwd = cwd
	if exe, err := os.Executable(); err == nil {
		o.SelfExe = exe
	}
	// No variable turns the fence off: a process inside a fenced pane sets
	// its children's environment (FN-R-15). Only --no-fence does.
	if noFence {
		if print {
			e.out("fence: off\n")
			return nil
		}
		return e.fenceExec(o.Cmd, nil)
	}
	if u, err := user.Current(); err == nil {
		o.PwHome = u.HomeDir
	}
	o.Pid = os.Getpid()
	o.Which = e.whichShim
	in, exe, err := fence.Gather(o)
	var shim *fence.ShimError
	if errors.As(err, &shim) {
		e.errf("daisugi fence: not starting: %v. Nothing was run.\n", shim)
		return exit(127)
	}
	if err != nil {
		return e.refuse("fence", errors.New("HOME is unset or not an absolute path"))
	}
	plan := fence.Plan(in)
	abi, kerr := fence.Check(weakIPC)
	if print {
		return e.fencePrint(in, plan, abi, kerr, asJSON)
	}
	if len(plan.Refusals) > 0 {
		for _, r := range plan.Refusals {
			e.errf("daisugi fence: not starting: %s\n", r)
		}
		return exit(1)
	}
	if kerr != nil {
		e.errf("daisugi fence: not starting the harness: %v.\n"+
			"Nothing was run. To run it without a fence, use --no-fence, or set fence = \"off\" in coppice's config.\n", kerr)
		return exit(1)
	}
	if exe == "" {
		e.errf("daisugi fence: %s is not on PATH.\n", o.Cmd[0])
		return exit(127)
	}
	if in.Tmpdir != "" {
		if err := fence.MakeTmpdir(in.Tmpdir, o.Tmpdir == ""); err != nil {
			e.errf("daisugi fence: not starting: the private temp dir: %v\n", err)
			return exit(1)
		}
	}
	argv := append([]string{o.Cmd[0]}, o.Cmd[1:]...)
	environ := fence.HarnessEnviron(in.Harness, fence.StripEnv(e.Environ))
	if in.Tmpdir != "" {
		environ = append(dropKey(environ, "TMPDIR"), "TMPDIR="+in.Tmpdir)
	}
	environ = append(environ, "DAISUGI_FENCED=landlock")
	// The plan file goes first, before any helper starts and before the
	// fence is applied: a run whose plan cannot be read back does not run.
	if planOut != "" {
		safeIn := in
		if len(in.Env) > 0 {
			safeEnv := make(map[string]string, len(in.Env))
			for k, v := range in.Env {
				if !fence.IsSecretEnv(k) {
					safeEnv[k] = v
				}
			}
			safeIn.Env = safeEnv
		}
		pf := fencePlanFile{V: 1, Input: safeIn, Plan: plan, Argv: argv, Environ: environ, Workspace: in.Workspace, Sandbox: sandbox}
		if err := writePlanFile(planOut, pf); err != nil {
			e.errf("daisugi fence: not starting: cannot write the plan file %s: %v. Nothing was run.\n", planOut, err)
			return exit(1)
		}
	}
	fence.EnsureHarnessDirs(in.Harness, in.Home, in.Workspace)
	e.fenceWardenServer(in)
	e.fenceRecord(in)
	if sandbox {
		return e.sandboxExec(in, plan, weakIPC, keep, o.SelfExe, exe, argv, environ)
	}
	_, xerr := fence.Exec(plan.Rules, weakIPC, fence.NewGuard(in), keep, exe, argv, environ)
	var ref *fence.ErrRefused
	if errors.As(xerr, &ref) {
		e.errf("daisugi fence: not starting: %s\n", ref.Why)
		return exit(1)
	}
	e.errf("daisugi fence: cannot start %s: %v\n", o.Cmd[0], xerr)
	return exit(126)
}

func dropKey(environ []string, key string) []string {
	out := environ[:0:0]
	for _, kv := range environ {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// fenceWardenServer makes sure the resident warden answers on each warden root
// that is in use, starting it outside the fence (before the ruleset) when
// it does not: inside the fence, the warden hook only asks it (FN-R-12). It
// says on stderr which server it started, and with what pid.
func (e *Env) fenceWardenServer(in fence.Input) {
	for _, root := range fence.WardenRoots(in) {
		if !fence.WardenOn(root) {
			continue
		}
		sock := wardenroot.Join(root, "warden.sock")
		state := probeWarden(sock)
		if state == wardenLive {
			continue
		}
		if state == wardenStale {
			_ = syscall.Unlink(sock)
		}
		pid := 0
		if self, err := os.Executable(); err == nil {
			if out, err := exec.Command(self, "fence", "--spawn-warden", root).Output(); err == nil {
				pid, _ = strconv.Atoi(strings.TrimSpace(string(out)))
			}
		}
		t0 := time.Now()
		for probeWarden(sock) != wardenLive && time.Since(t0) < startServerWait {
			time.Sleep(10 * time.Millisecond)
		}
		if probeWarden(sock) == wardenLive {
			e.errf("daisugi fence: started the resident warden on %s (pid %d)\n", sock, pid)
		} else {
			e.errf("daisugi fence: the resident warden did not start on %s; the warden hook will deny every call. "+
				"Run `daisugi warden serve --root %s` to see why.\n", sock, root)
		}
	}
}

// fenceRecord writes the fence run record in each warden root that is on.
// This process becomes the harness (exec keeps the pid) and is still
// outside the fence. It runs last, after any helper this process started,
// so no unfenced process descends from a recorded pid: the resident warden
// reads the record as "this caller is fenced" (FN-R-21, ADR-0028).
//
// The record names the herdr pane this run started in, read from this
// process's own environment before the ruleset: the resident warden sends
// a fenced hook's herdr report only to that pane.
func (e *Env) fenceRecord(in fence.Input) {
	herdrPane := e.env["HERDR_PANE_ID"]
	if herdrPane == "" {
		herdrPane = e.env["HERDR_PANE"]
	}
	for _, root := range fence.WardenRoots(in) {
		if !fence.WardenOn(root) {
			continue
		}
		if err := fenceruns.Register(root, os.Getpid(), in.Workspace, herdrPane); err != nil {
			e.errf("daisugi fence: cannot record this run in %s (%v); the resident warden will treat its calls as unfenced\n", root, err)
		}
	}
}

// fenceExec runs the command with no fence.
func (e *Env) fenceExec(cmd []string, extra []string) error {
	path := cmd[0]
	if !strings.Contains(path, "/") {
		found := ""
		for _, d := range strings.Split(e.env["PATH"], ":") {
			if d == "" {
				continue
			}
			p := d + "/" + path
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				found = p
				break
			}
		}
		if found == "" {
			e.errf("daisugi fence: %s is not on PATH.\n", cmd[0])
			return exit(127)
		}
		path = found
	}
	err := syscall.Exec(path, cmd, append(append([]string{}, e.Environ...), extra...))
	e.errf("daisugi fence: cannot start %s: %v\n", cmd[0], err)
	return exit(126)
}

type fencePrinted struct {
	Harness     string       `json:"harness"`
	Workspace   string       `json:"workspace"`
	Home        string       `json:"home"`
	Tmpdir      string       `json:"tmpdir"`
	LandlockABI *int         `json:"landlock_abi"`
	Landlock    string       `json:"landlock"`
	Rules       []fence.Rule `json:"rules"`
	Notes       []string     `json:"notes"`
	Refusals    []string     `json:"refusals"`
}

func (e *Env) fencePrint(in fence.Input, plan fence.Output, abi int, kerr error, asJSON bool) error {
	p := fencePrinted{Harness: in.Harness, Workspace: in.Workspace, Home: in.Home, Tmpdir: in.Tmpdir,
		Rules: plan.Rules, Notes: plan.Notes, Refusals: plan.Refusals}
	if kerr == nil {
		p.LandlockABI = &abi
		p.Landlock = "ok"
	} else {
		p.Landlock = kerr.Error()
	}
	if asJSON {
		b, _ := json.MarshalIndent(p, "", "  ")
		e.out("%s\n", b)
		return nil
	}
	h := p.Harness
	if h == "" {
		h = "(none)"
	}
	e.out("harness %s, workspace %s\n", h, p.Workspace)
	if kerr == nil {
		e.out("landlock: ABI %d\n", abi)
	} else {
		e.out("landlock: unusable (%s). The harness would not start.\n", p.Landlock)
	}
	for _, r := range p.Rules {
		e.out("  %-7s %s\n", r.Mode, r.Path)
	}
	for _, n := range p.Notes {
		e.out("note: %s\n", n)
	}
	for _, r := range p.Refusals {
		e.out("refused: %s\n", r)
	}
	e.out("network: not limited (Landlock limits ports, not hosts)\n")
	return nil
}

// fencePlanFrom is the hidden test hook: the oracle's input in, its output
// out, so clients/fence_compare.py can run the golden cases through this
// binary.
func (e *Env) fencePlanFrom(src string) error {
	var r io.Reader = e.Stdin
	if src != "-" {
		f, err := os.Open(src)
		if err != nil {
			return e.refuse("fence", err)
		}
		defer f.Close()
		r = f
	}
	var in fence.Input
	if err := json.NewDecoder(r).Decode(&in); err != nil {
		return e.refuse("fence", err)
	}
	b, _ := json.Marshal(fence.Plan(in))
	e.out("%s\n", b)
	return nil
}

// whichShim asks mise, before the fence, for the real binary behind a shim.
// It runs on a pane's behalf outside the fence, so nothing of the pane's
// reaches it (security Medium on fence-mise): see shimWhich.
func (e *Env) whichShim(mise, name string) (string, error) {
	// The password database's entry for this uid, never $HOME or $USER
	// (security review; as pando.WardenHome, 8aa3b147).
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil || !strings.HasPrefix(u.HomeDir, "/") {
		return "", errors.New("no home in the password database")
	}
	return shimWhich(mise, name, u.HomeDir, u.Username)
}

// shimWhich runs `MISE which NAME`: the mise the shim resolved to, by its
// absolute path, from /, with only HOME and USER (from the password
// database) and a fixed PATH. So no mise.toml in the pane's folder or above
// it, and no MISE_* or other variable the pane set, is read; only mise's
// global config, which the fence keeps read-only.
func shimWhich(mise, name, home, username string) (string, error) {
	cmd := exec.Command(mise, "which", name)
	cmd.Dir = "/"
	cmd.Env = []string{"HOME=" + home, "USER=" + username, "PATH=/usr/bin:/bin"}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
