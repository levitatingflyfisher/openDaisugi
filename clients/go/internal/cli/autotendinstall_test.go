package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/config"
)

// Auto-tend is part of the default install. Install is built
// in Go only (INS-5), so these tests hold its rules.

// schedHome is a home with Claude Code, and a bin directory holding the
// named tools as do-nothing programs. The scheduler is faked: calls is
// every command the install would have run, and crontab is the account's
// crontab as the fake keeps it.
type schedHome struct {
	home, bin string
	calls     []string
	crontab   string
}

func newSchedHome(t *testing.T, tools ...string) *schedHome {
	t.Helper()
	h := &schedHome{home: t.TempDir()}
	h.bin = filepath.Join(h.home, "bin")
	for _, d := range []string{filepath.Join(h.home, ".claude"), h.bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range tools {
		if err := os.WriteFile(filepath.Join(h.bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := schedulerTool
	schedulerTool = func(_ *Env, stdin, name string, args ...string) (string, error) {
		h.calls = append(h.calls, name+" "+strings.Join(args, " "))
		if name == "crontab" && len(args) == 1 && args[0] == "-l" {
			return h.crontab, nil
		}
		if name == "crontab" && len(args) == 1 && args[0] == "-" {
			h.crontab = stdin
		}
		return "", nil
	}
	t.Cleanup(func() { schedulerTool = old })
	return h
}

// account makes this home the account's own, as the passwd database says.
func (h *schedHome) account(t *testing.T) {
	t.Helper()
	old := passwdHome
	passwdHome = func() (string, error) { return h.home, nil }
	t.Cleanup(func() { passwdHome = old })
}

func (h *schedHome) run(t *testing.T, stdin string, extra []string, args ...string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(&Env{
		Args: args, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb,
		Environ: append([]string{"HOME=" + h.home, "PATH=" + h.bin}, extra...),
	})
	return code, out.String() + errb.String()
}

func (h *schedHome) cfg(t *testing.T) config.Config {
	t.Helper()
	c, err := config.Load(filepath.Join(h.home, ".opendaisugi", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (h *schedHome) timer() string {
	_, timer := tendUnitPaths(h.home)
	b, _ := os.ReadFile(timer)
	return string(b)
}

func TestInstallYesTurnsAutoTendOnAndNeverSaysYesToPaid(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	code, out := h.run(t, "", nil, "install", "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	c := h.cfg(t)
	if c.AutoTend == nil || !*c.AutoTend || c.AutoTendPaid {
		t.Fatalf("auto_tend %v paid %v", c.AutoTend, c.AutoTendPaid)
	}
	for _, want := range []string{"Auto-tend is on.", "no local model is set up yet", "It is not started from this home"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in\n%s", want, out)
		}
	}
	if !strings.HasPrefix(h.timer(), tendUnitMark) || len(h.calls) != 0 {
		t.Fatalf("timer %q calls %v", h.timer(), h.calls)
	}
}

func TestTheAccountHomeStartsTheTimer(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	h.account(t)
	code, out := h.run(t, "", nil, "install", "--yes")
	if code != 0 || !strings.Contains(out, "Timer daisugi-tend.timer runs each night at 02:30.") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	want := []string{"systemctl --user daemon-reload", "systemctl --user enable --now daisugi-tend.timer"}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls %v", h.calls)
	}
}

func TestNoSystemctlVariableStartsNothing(t *testing.T) {
	h := newSchedHome(t, "systemctl", "crontab")
	h.account(t)
	if code, out := h.run(t, "", []string{"DAISUGI_NO_SYSTEMCTL=1"}, "install", "--yes"); code != 0 || len(h.calls) != 0 {
		t.Fatalf("exit %d calls %v\n%s", code, h.calls, out)
	}
}

func TestInstallAsksOnceDefaultYesAndPaidDefaultNo(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	code, out := h.run(t, "y\n\n\n", nil, "install")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"Tend your repeated tasks each night", "Use paid Claude for it"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in\n%s", want, out)
		}
	}
	if c := h.cfg(t); c.AutoTend == nil || !*c.AutoTend || c.AutoTendPaid {
		t.Fatalf("auto_tend %v paid %v", c.AutoTend, c.AutoTendPaid)
	}
}

func TestInstallRecordsThePaidYes(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	if code, out := h.run(t, "y\ny\ny\n", nil, "install"); code != 0 || !h.cfg(t).AutoTendPaid {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestInstallNoLeavesItOffWithNoTimer(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	code, out := h.run(t, "y\nn\n", nil, "install")
	if c := h.cfg(t); code != 0 || c.AutoTend == nil || *c.AutoTend || strings.Contains(out, "Use paid Claude") {
		t.Fatalf("exit %d auto_tend %v\n%s", code, c.AutoTend, out)
	}
	if h.timer() != "" || !strings.Contains(out, "Auto-tend is off.") {
		t.Fatalf("timer %q\n%s", h.timer(), out)
	}
}

func TestInstallWithALocalModelAsksNothingAboutPaid(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	dd := filepath.Join(h.home, ".opendaisugi")
	if err := os.MkdirAll(dd, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dd, "local_tier1.json"), []byte(`{"model": "ollama/q", "base_url": "http://localhost:11434", "host_kind": "ollama"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := h.run(t, "y\n\n", nil, "install")
	if code != 0 || strings.Contains(out, "Use paid Claude") || !strings.Contains(out, "tends on ollama/q") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestASecondInstallAsksNothingAndKeepsTheTimer(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	h.run(t, "", nil, "install", "--yes")
	code, out := h.run(t, "y\n", nil, "install")
	if code != 0 || strings.Contains(out, "Tend your repeated tasks") || h.timer() == "" {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestUninstallRemovesOurTimerAndKeepsTheOwners(t *testing.T) {
	h := newSchedHome(t, "systemctl")
	h.account(t)
	h.run(t, "", nil, "install", "--yes")
	service, timer := tendUnitPaths(h.home)
	if err := os.WriteFile(service, []byte("[Service]\nExecStart=/bin/true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.calls = nil
	code, out := h.run(t, "", nil, "install", "--uninstall", "--yes")
	if code != 0 || !strings.Contains(out, "Removed the daisugi-tend timer.") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(timer); !os.IsNotExist(err) {
		t.Fatalf("the timer is still there: %v", err)
	}
	if _, err := os.Stat(service); err != nil {
		t.Fatalf("the owner's own unit was removed: %v", err)
	}
	if !strings.Contains(strings.Join(h.calls, "|"), "systemctl --user disable --now daisugi-tend.timer") {
		t.Fatalf("calls %v", h.calls)
	}
}

func TestNoSystemdIsOneCronLineKeptOnceAndRemoved(t *testing.T) {
	h := newSchedHome(t, "crontab")
	h.account(t)
	h.crontab = "0 1 * * * other\n"
	h.run(t, "", nil, "install", "--yes")
	h.run(t, "", nil, "install", "--yes")
	if strings.Count(h.crontab, tendCronMark) != 1 || !strings.HasPrefix(h.crontab, "0 1 * * * other\n") {
		t.Fatalf("crontab %q", h.crontab)
	}
	if !strings.Contains(h.crontab, "30 2 * * * ") || !strings.Contains(h.crontab, " hook auto-tend --data-dir ") {
		t.Fatalf("crontab %q", h.crontab)
	}
	if code, out := h.run(t, "", nil, "install", "--uninstall", "--yes"); code != 0 || h.crontab != "0 1 * * * other\n" {
		t.Fatalf("exit %d crontab %q\n%s", code, h.crontab, out)
	}
}

func TestAScratchHomeWritesNoCrontab(t *testing.T) {
	h := newSchedHome(t, "crontab")
	code, out := h.run(t, "", nil, "install", "--yes")
	if code != 0 || len(h.calls) != 0 || !strings.Contains(out, "No cron line was added from this home") {
		t.Fatalf("exit %d calls %v\n%s", code, h.calls, out)
	}
}

func TestTheTimerRunsInTheBatchWindow(t *testing.T) {
	timer := tendTimerText()
	for _, want := range []string{"OnCalendar=*-*-* 02:30:00", "RandomizedDelaySec=30min", "Persistent=true"} {
		if !strings.Contains(timer, want) {
			t.Fatalf("no %q in %q", want, timer)
		}
	}
	svc := tendServiceText("/opt/my bin/daisugi", "/d")
	if !strings.Contains(svc, "ExecStart='/opt/my bin/daisugi' hook auto-tend --data-dir /d\n") || !strings.Contains(svc, "Nice=19") {
		t.Fatalf("service %q", svc)
	}
	if got := tendCronLine("/opt/bin/daisugi", "/d"); got != "30 2 * * * /opt/bin/daisugi hook auto-tend --data-dir /d # daisugi-tend" {
		t.Fatalf("cron %q", got)
	}
}

// A failed install writes nothing more: no auto-tend config, no timer, no
// scheduler call. The oracle writes no such files on a failed runtime, and
// the user runs install again once the runtime is fixed (cases `install
// warden pre dict`, `install warden settings list`).
func TestAFailedInstallSetsUpNoAutoTend(t *testing.T) {
	for name, settings := range map[string]string{
		"pre dict":      `{"hooks": {"PreToolUse": {}}}`,
		"settings list": `{"hooks": []}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newSchedHome(t, "systemctl", "crontab")
			h.account(t)
			if err := os.WriteFile(filepath.Join(h.home, ".claude", "settings.json"), []byte(settings), 0o644); err != nil {
				t.Fatal(err)
			}
			code, out := h.run(t, "", nil, "install", "--yes")
			if code != 1 || !strings.Contains(out, "Failed: Claude Code") {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if strings.Contains(out, "Auto-tend") {
				t.Fatalf("auto-tend after a failed install:\n%s", out)
			}
			if _, err := os.Stat(filepath.Join(h.home, ".opendaisugi", "config.yaml")); err == nil {
				t.Fatalf("config.yaml written after a failed install")
			}
			if h.timer() != "" || len(h.calls) != 0 {
				t.Fatalf("timer %q calls %v", h.timer(), h.calls)
			}
		})
	}
}
