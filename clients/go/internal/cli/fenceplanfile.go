package cli

import (
	"encoding/json"
	"errors"
	"os"
	"syscall"

	"daisugi-verify/internal/fence"
)

// fencePlanFile is fence.PlanFile: what `daisugi fence --plan-out` writes
// and `--plan-from` runs under (the resident MCP interface, "The fence").
// Coppice names the file in a pane's own folder, which the pane cannot
// reach, and the resident service reads it (fence.ReadPlanFile) to run a
// plan under that pane's fence. One type, one reader, for both.
type fencePlanFile = fence.PlanFile

// writePlanFile makes path new (O_EXCL, never through a link), mode 0600
// whatever the umask, and writes the plan. A file it made and could not
// finish is removed.
func writePlanFile(path string, pf fencePlanFile) error {
	body, err := json.Marshal(pf)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(append(body, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// readPlanFile is fence.ReadPlanFile, which the resident service shares.
func readPlanFile(path string) (fencePlanFile, error) { return fence.ReadPlanFile(path) }

// fencePlanRun is `daisugi fence --plan-from FILE -- COMMAND`: COMMAND runs
// under exactly the plan in FILE. The rules, the workspace (its cwd), the
// env and the sandbox are the file's; the caller's own count for nothing
// (security condition 2: they come from coppice's record of the pane). It
// starts the resident warden and writes the fence-run record as any fenced
// start does, and runs nothing once the pane's private temp dir is gone.
func (e *Env) fencePlanRun(src string, weakIPC bool, keep []int, cmd []string) error {
	pf, err := readPlanFile(src)
	if err != nil {
		e.errf("daisugi fence: not starting: the plan file %s: %v. Nothing was run.\n", src, err)
		return exit(1)
	}
	if _, kerr := fence.Check(weakIPC); kerr != nil {
		e.errf("daisugi fence: not starting: %v. Nothing was run.\n", kerr)
		return exit(1)
	}
	if pf.Input.Tmpdir != "" {
		if st, err := os.Lstat(pf.Input.Tmpdir); err != nil || !st.IsDir() {
			e.errf("daisugi fence: not starting: the plan's private temp dir %s is gone, so its run has ended. Nothing was run.\n",
				pf.Input.Tmpdir)
			return exit(1)
		}
	}
	if err := os.Chdir(pf.Workspace); err != nil {
		e.errf("daisugi fence: not starting: the plan's workspace: %v. Nothing was run.\n", err)
		return exit(1)
	}
	exe, err := fence.FindCommand(cmd[0], pf.Environ, pf.Workspace, e.whichShim)
	if err != nil {
		e.errf("daisugi fence: not starting: %v. Nothing was run.\n", err)
		return exit(127)
	}
	if exe == "" {
		e.errf("daisugi fence: %s is not on the plan's PATH.\n", cmd[0])
		return exit(127)
	}
	e.fenceWardenServer(pf.Input)
	e.fenceRecord(pf.Input)
	if pf.Sandbox {
		// The pane is live and its private temp dir is its own: the inner
		// plan goes to bwrap on a descriptor, never as a file there.
		self, _ := os.Executable()
		return e.sandboxExecFD(pf.Input, pf.Plan, weakIPC, keep, self, exe, cmd, pf.Environ)
	}
	_, xerr := fence.Exec(pf.Plan.Rules, weakIPC, fence.NewGuard(pf.Input), keep, exe, cmd, pf.Environ)
	var ref *fence.ErrRefused
	if errors.As(xerr, &ref) {
		e.errf("daisugi fence: not starting: %s\n", ref.Why)
		return exit(1)
	}
	e.errf("daisugi fence: cannot start %s: %v\n", cmd[0], xerr)
	return exit(126)
}
