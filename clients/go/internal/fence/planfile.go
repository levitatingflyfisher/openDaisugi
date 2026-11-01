package fence

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// PlanFile is the pane's plan file (the interface of 15 Nov): what
// `daisugi fence --plan-out FILE` writes before it applies itself, and what
// the resident MCP service and `daisugi fence --plan-from FILE -- CMD` read
// to run a fenced pane's run_plan under exactly that pane's fence. The file
// sits in the pane's coppice folder, which the pane cannot reach, so the
// pane cannot change its own plan.
type PlanFile struct {
	V         int      `json:"v"`
	Input     Input    `json:"input"`
	Plan      Output   `json:"plan"`
	Argv      []string `json:"argv"`
	Environ   []string `json:"environ"`
	Workspace string   `json:"workspace"`
	Sandbox   bool     `json:"sandbox"`
}

// PlanFileVersion is the version this binary reads and writes.
const PlanFileVersion = 1

// maxPlanFile bounds what ReadPlanFile reads: a plan is a few kilobytes.
const maxPlanFile = 4 << 20

// ReadPlanFile reads and checks a plan file; its errors are short, for a
// caller to prefix with the path. It refuses anything but a
// regular file of this uid with mode 0600 (no symlink is followed), a body
// that is not version 1 or names a key this binary does not know, a plan
// with no workspace, and a plan with refusals: the fence never starts
// under one of those.
func ReadPlanFile(path string) (PlanFile, error) {
	var pf PlanFile
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, syscall.ELOOP) {
		return pf, errors.New("not a regular file")
	}
	if err != nil {
		// A file this user cannot read: say its mode, which is the cause.
		if st, serr := os.Lstat(path); serr == nil && st.Mode().IsRegular() && st.Mode().Perm() != 0o600 {
			return pf, fmt.Errorf("mode %04o, not 0600", st.Mode().Perm())
		}
		return pf, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return pf, err
	}
	if !st.Mode().IsRegular() {
		return pf, errors.New("not a regular file")
	}
	if st.Mode().Perm() != 0o600 {
		return pf, fmt.Errorf("mode %04o, not 0600", st.Mode().Perm())
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || int(sys.Uid) != os.Getuid() {
		return pf, errors.New("not this user's file")
	}
	body, err := io.ReadAll(io.LimitReader(f, maxPlanFile+1))
	if err != nil {
		return pf, err
	}
	if len(body) > maxPlanFile {
		return pf, fmt.Errorf("larger than %d bytes", maxPlanFile)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&pf); err != nil {
		return PlanFile{}, fmt.Errorf("not a plan file: %v", err)
	}
	if pf.V != PlanFileVersion {
		return PlanFile{}, fmt.Errorf("version %d, not %d", pf.V, PlanFileVersion)
	}
	if pf.Workspace == "" {
		return PlanFile{}, errors.New("no workspace")
	}
	if len(pf.Plan.Refusals) > 0 {
		return PlanFile{}, fmt.Errorf("the plan has refusals: %v", pf.Plan.Refusals)
	}
	return pf, nil
}
