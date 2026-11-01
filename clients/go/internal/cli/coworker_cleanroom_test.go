package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/config"
)

func runCleanroomCLI(t *testing.T, home, xdgData, xdgConfig, binPath string, args ...string) (int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	env := &Env{
		Args:   args,
		Stdin:  strings.NewReader(""),
		Stdout: &out,
		Stderr: &errBuf,
		Environ: []string{
			"HOME=" + home,
			"XDG_DATA_HOME=" + xdgData,
			"XDG_CONFIG_HOME=" + xdgConfig,
			"XDG_STATE_HOME=" + filepath.Join(home, ".local/state"),
			"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
			"DAISUGI_NO_SYSTEMCTL=1",
			"PATH=" + binPath,
		},
	}
	code := Main(env)
	return code, out.String(), errBuf.String()
}

func TestCoworkerCleanroomOnboardingFlow(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	xdgData := filepath.Join(root, "xdg-data")
	xdgConfig := filepath.Join(root, "xdg-config")
	workspace := filepath.Join(root, "work")
	fakeBin := filepath.Join(root, "bin")
	for _, d := range []string{home, xdgData, xdgConfig, workspace, fakeBin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, prog := range []string{"agy", "sprig"} {
		if err := os.WriteFile(filepath.Join(fakeBin, prog), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. install --help is provider-agnostic for --api-key-env.
	code, out, errOut := runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin, "install", "--help")
	if code != 0 {
		t.Fatalf("install --help: code=%d stderr=%s", code, errOut)
	}
	if strings.Contains(out, "Anthropic API key") || !strings.Contains(out, "provider API key") {
		t.Fatalf("--api-key-env help should be provider-agnostic:\n%s", out)
	}

	// 2. install --dry-run detects agy and sprig in a fresh cleanroom HOME.
	code, out, errOut = runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin, "install", "--dry-run")
	if code != 0 {
		t.Fatalf("install --dry-run: code=%d stdout=%s stderr=%s", code, out, errOut)
	}
	if !strings.Contains(out, "agy") || !strings.Contains(out, "sprig") {
		t.Fatalf("expected agy and sprig detected:\n%s", out)
	}
	if strings.Contains(out, "No supported agent runtimes") {
		t.Fatalf("unexpected no-runtimes message:\n%s", out)
	}

	// 3. Apply sprig-coworker recipe with an OpenAI-compatible provider profile.
	code, out, errOut = runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin,
		"recipe", "apply", "sprig-coworker",
		"--set", "profile=alice",
		"--set", "wire=openai",
		"--set", "base_url=http://127.0.0.1:11434/v1",
		"--set", "model=mock-coder",
		"--set", "key_env=COWORKER_API_KEY",
		"--set", "pando_store=alice",
		"--set", "workspace="+workspace,
		"--yes",
	)
	if code != 0 {
		t.Fatalf("recipe apply sprig-coworker failed: code=%d stdout=%s stderr=%s", code, out, errOut)
	}

	dataDir := filepath.Join(xdgData, "opendaisugi")
	cfgPath := filepath.Join(dataDir, "config.yaml")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if cfg.DefaultProfile == nil || *cfg.DefaultProfile != "alice" {
		t.Fatalf("default_profile = %v, want alice", cfg.DefaultProfile)
	}
	ps := agentprof.Resolve(agentprof.ConfiguredTable(dataDir), func(k string) (string, bool) {
		if k == "COWORKER_API_KEY" {
			return "sk-test", true
		}
		return "", false
	})
	ps.DefaultProfile = agentprof.ConfiguredDefault(dataDir)
	prof, why := ps.Lookup(nil)
	if prof == nil || why != "" {
		t.Fatalf("Lookup(default) failed: %s", why)
	}
	if prof.Name != "alice" || prof.Wire != "openai" || prof.Model == nil || *prof.Model != "mock-coder" {
		t.Fatalf("unexpected resolved profile: %+v", prof)
	}
	if prof.PandoStore == nil || *prof.PandoStore != "alice" {
		t.Fatalf("unexpected pando_store: %+v", prof.PandoStore)
	}

	// Starter warden envelope exists from recipe warden-init.
	envFile := filepath.Join(dataDir, "warden/envelopes/default.json")
	if _, err := os.Stat(envFile); err != nil {
		t.Fatalf("starter envelope missing: %v", err)
	}

	// 4. Private Pando store works cleanly in cleanroom XDG_DATA_HOME.
	code, out, errOut = runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin, "pando", "--store", "alice", "status")
	if code != 0 {
		t.Fatalf("pando status failed: code=%d stdout=%s stderr=%s", code, out, errOut)
	}

	// 5. Recipe refuses reserved owner Pando stores and CLI wire base_url.
	code, _, errOut = runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin,
		"recipe", "apply", "sprig-coworker",
		"--set", "profile=bad-store",
		"--set", "wire=openai",
		"--set", "pando_store=work",
		"--yes",
	)
	if code != 2 || !strings.Contains(errOut, "work or home") {
		t.Fatalf("expected refusal for pando_store=work: code=%d stderr=%s", code, errOut)
	}
	code, _, errOut = runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin,
		"recipe", "apply", "sprig-coworker",
		"--set", "profile=bad-agy",
		"--set", "wire=agy",
		"--set", "base_url=http://127.0.0.1:9999",
		"--yes",
	)
	if code != 2 || !strings.Contains(errOut, "takes no base_url") {
		t.Fatalf("expected refusal for agy base_url: code=%d stderr=%s", code, errOut)
	}

	// 6. Revert cleanly removes profile, default_profile, and starter envelope.
	code, out, errOut = runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin, "recipe", "revert", "sprig-coworker", "--yes")
	if code != 0 {
		t.Fatalf("recipe revert failed: code=%d stdout=%s stderr=%s", code, out, errOut)
	}
	if _, err := os.Stat(envFile); err == nil {
		t.Fatal("starter envelope remained after revert")
	}
	cfgAfter, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfgAfter.DefaultProfile != nil {
		t.Fatalf("default_profile remained after revert: %v", *cfgAfter.DefaultProfile)
	}
	if tbl := agentprof.ConfiguredTable(dataDir); tbl != nil && tbl.Kind == config.Map && len(tbl.Keys) > 0 {
		t.Fatalf("agent_profiles remained after revert: %v", tbl.Keys)
	}

	// 7. Standalone `daisugi warden init --workspace <ws>` works in cleanroom HOME.
	code, out, errOut = runCleanroomCLI(t, home, xdgData, xdgConfig, fakeBin, "warden", "init", "--workspace", workspace)
	if code != 0 {
		t.Fatalf("warden init failed: code=%d stdout=%s stderr=%s", code, out, errOut)
	}
	if _, err := os.Stat(envFile); err != nil {
		t.Fatalf("warden init did not write default.json: %v", err)
	}

	// 8. Auto-tend systemd unit carries EnvironmentFile=-%h/.config/opendaisugi/env.
	if svc := tendServiceText("/opt/bin/daisugi", dataDir); !strings.Contains(svc, "EnvironmentFile=-%h/.config/opendaisugi/env\n") {
		t.Fatalf("tendServiceText missing EnvironmentFile: %s", svc)
	}
}
