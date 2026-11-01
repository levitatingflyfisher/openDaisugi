package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"daisugi-verify/internal/config"
	"daisugi-verify/internal/install"
	"daisugi-verify/internal/verify"
	"daisugi-verify/internal/wardenroot"
)

// Auto-tend is part of the default install: the install promises it.
// Install is built in Go only (INS-5), so these rules live here and in
// autotendinstall_test.go.

// tendUnit is the systemd user units' base name.
const tendUnit = "daisugi-tend"

// tendUnitMark is the first line of a unit install wrote. A unit file
// without it is the owner's own and is never removed.
const tendUnitMark = "# Managed by daisugi install."

// tendCronMark ends the one crontab line install writes.
const tendCronMark = "# daisugi-tend"

// tendTimerText runs the tend in the batch window: 02:30, with up to half
// an hour of random delay, and a missed night caught up after a sleep.
func tendTimerText() string {
	return tendUnitMark + "\n[Unit]\nDescription=openDaisugi: turn captures into traces and tend them\n\n" +
		"[Timer]\nOnCalendar=*-*-* 02:30:00\nRandomizedDelaySec=30min\nPersistent=true\n\n" +
		"[Install]\nWantedBy=timers.target\n"
}

// tendServiceText is the one-shot run the timer starts, at the lowest CPU
// and disk priority.
func tendServiceText(self, dataDir string) string {
	return tendUnitMark + "\n[Unit]\nDescription=openDaisugi auto-tend\n\n" +
		"[Service]\nType=oneshot\nEnvironmentFile=-%h/.config/opendaisugi/env\nExecStart=" + verify.ShlexQuote(self) + " hook auto-tend --data-dir " +
		verify.ShlexQuote(dataDir) + "\nNice=19\nIOSchedulingClass=idle\n"
}

// tendCronLine is the same window for a box with no systemd.
func tendCronLine(self, dataDir string) string {
	return "30 2 * * * " + verify.ShlexQuote(self) + " hook auto-tend --data-dir " + verify.ShlexQuote(dataDir) +
		" " + tendCronMark
}

func tendUnitPaths(home string) (service, timer string) {
	d := wardenroot.Join(home, ".config/systemd/user")
	return filepath.Join(d, tendUnit+".service"), filepath.Join(d, tendUnit+".timer")
}

// accountScheduler is whether install may act on the account's own
// scheduler: only for the account's real home, as the passwd database
// gives it, and never with DAISUGI_NO_SYSTEMCTL set. A test or a compare
// run in a scratch home never starts a timer or writes a crontab.
func (e *Env) accountScheduler() bool {
	if e.env["DAISUGI_NO_SYSTEMCTL"] != "" {
		return false
	}
	h, err := passwdHome()
	return err == nil && h != "" && filepath.Clean(h) == filepath.Clean(e.home)
}

// schedulerTool runs a scheduler command with a timeout; a test replaces
// it.
var schedulerTool = func(e *Env, stdin string, name string, args ...string) (string, error) {
	bin, err := install.LookPath(e.env)(name)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = e.Environ
	if stdin != "" || name == "crontab" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.Output()
	return string(out), err
}

func (e *Env) hasTool(name string) bool {
	_, err := install.LookPath(e.env)(name)
	return err == nil
}

// installAutoTend asks once, default yes; --yes takes the default. When it
// is on and no local model is set up, it asks about paid Claude, default
// no; --yes never says yes to paid. Then the nightly run.
func (e *Env) installAutoTend(cfgPath string, yes bool) error {
	dataDir := filepath.Dir(cfgPath)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return e.refuse("install", fmt.Errorf("%s is not one this binary rewrites: %w", cfgPath, err))
	}
	if cfg.AutoTend == nil {
		on := true
		if !yes {
			if on, err = e.confirmDefault("\nTend your repeated tasks each night, so openDaisugi learns them? "+
				"It runs on a local model; it never spends paid Claude unless you say so.", true); err != nil {
				return err
			}
		}
		update := map[string]any{"auto_tend": on}
		cfg.AutoTend = &on
		if on && !yes && autoTendModel(cfg, dataDir) == nil {
			paid, err := e.confirmDefault("No local model is set up. Use paid Claude for it (Claude Code or the API)?", false)
			if err != nil {
				return err
			}
			update["auto_tend_paid"] = paid
			cfg.AutoTendPaid = paid
		}
		if err := e.saveInstallConfig(cfgPath, update); err != nil {
			return err
		}
	}
	if !*cfg.AutoTend {
		e.out("Auto-tend is off. Run `daisugi tend` yourself whenever you want it.\n")
		return nil
	}
	if m := autoTendModel(cfg, dataDir); m == nil {
		e.out("Auto-tend is on. Each night captures become traces. Tend waits until a local " +
			"model is set up (`daisugi tiers setup`): no local model is set up yet.\n")
	} else {
		e.out("Auto-tend is on. Each night it turns captures into traces and tends on %s.\n", m.Model)
	}
	self, err := install.Self()
	if err != nil {
		e.out("The nightly run was not set up: this binary's path is unknown. Run `daisugi hook auto-tend` from your scheduler.\n")
		return nil
	}
	return e.installTendSchedule(self, dataDir)
}

// installTendSchedule writes the timer and its service and starts the
// timer, or adds one cron line where there is no systemd.
func (e *Env) installTendSchedule(self, dataDir string) error {
	if e.hasTool("systemctl") {
		service, timer := tendUnitPaths(e.home)
		if err := os.MkdirAll(filepath.Dir(timer), 0o777); err != nil {
			return e.fail("install", err)
		}
		for p, text := range map[string]string{service: tendServiceText(self, dataDir), timer: tendTimerText()} {
			if _, err := wardenroot.WriteFile(p, text); err != nil {
				return e.fail("install", err)
			}
		}
		start := "systemctl --user enable --now " + tendUnit + ".timer"
		if !e.accountScheduler() {
			e.out("Timer written to %s. It is not started from this home: run `%s`.\n", filepath.Dir(timer), start)
			return nil
		}
		if _, err := schedulerTool(e, "", "systemctl", "--user", "daemon-reload"); err == nil {
			_, err = schedulerTool(e, "", "systemctl", "--user", "enable", "--now", tendUnit+".timer")
			if err == nil {
				e.out("Timer %s.timer runs each night at 02:30.\n", tendUnit)
				return nil
			}
		}
		e.out("Timer written to %s, but systemd did not start it: run `%s`.\n", filepath.Dir(timer), start)
		return nil
	}
	line := tendCronLine(self, dataDir)
	if !e.hasTool("crontab") {
		e.out("No systemd and no cron here: run `daisugi hook auto-tend` yourself, or from your scheduler.\n")
		return nil
	}
	if !e.accountScheduler() {
		e.out("No systemd here. No cron line was added from this home: add `%s`.\n", line)
		return nil
	}
	kept := e.crontabWithoutMark()
	if _, err := schedulerTool(e, kept+line+"\n", "crontab", "-"); err != nil {
		e.out("The cron line was not added: add `%s`.\n", line)
		return nil
	}
	e.out("A cron line runs it each night at 02:30.\n")
	return nil
}

// crontabWithoutMark is the account's crontab with install's line taken
// out; empty when there is none.
func (e *Env) crontabWithoutMark() string {
	out, err := schedulerTool(e, "", "crontab", "-l")
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, ln := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if ln == "" && b.Len() == 0 {
			continue
		}
		if strings.HasSuffix(strings.TrimRight(ln, " \t"), tendCronMark) {
			continue
		}
		b.WriteString(ln + "\n")
	}
	return b.String()
}

func isOurTendUnit(p string) bool {
	b, err := os.ReadFile(p)
	return err == nil && strings.HasPrefix(string(b), tendUnitMark)
}

// removeTendSchedule is the uninstall side: the timer stopped and its two
// units removed when install wrote them, and the cron line taken out.
func (e *Env) removeTendSchedule() {
	service, timer := tendUnitPaths(e.home)
	ours := isOurTendUnit(timer) || isOurTendUnit(service)
	if ours {
		if e.accountScheduler() && e.hasTool("systemctl") {
			_, _ = schedulerTool(e, "", "systemctl", "--user", "disable", "--now", tendUnit+".timer")
		}
		for _, p := range []string{timer, service} {
			if isOurTendUnit(p) {
				_ = os.Remove(p)
			}
		}
		if e.accountScheduler() && e.hasTool("systemctl") {
			_, _ = schedulerTool(e, "", "systemctl", "--user", "daemon-reload")
		}
		e.out("Removed the %s timer.\n", tendUnit)
	}
	if e.accountScheduler() && e.hasTool("crontab") {
		out, err := schedulerTool(e, "", "crontab", "-l")
		if err == nil && strings.Contains(out, tendCronMark) {
			if _, err := schedulerTool(e, e.crontabWithoutMark(), "crontab", "-"); err == nil {
				e.out("Removed the auto-tend cron line.\n")
			}
		}
	}
}
