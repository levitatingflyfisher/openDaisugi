package supervise

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runHelpWithIsolatedXDG(t *testing.T, bin string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Isolate XDG_CONFIG_HOME and XDG_CACHE_HOME into a writable temp dir so
	// sandboxed CLIs (such as opencode) do not fail creating config directories,
	// while preserving XDG_DATA_HOME so mise shims resolve local installs offline.
	tmp := t.TempDir()
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "XDG_CONFIG_HOME=") ||
			strings.HasPrefix(kv, "XDG_CACHE_HOME=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"XDG_CONFIG_HOME="+filepath.Join(tmp, "config"),
		"XDG_CACHE_HOME="+filepath.Join(tmp, "cache"),
	)

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func TestVerifyHarnessFlagsContractHelpers(t *testing.T) {
	if !HelpContainsFlag("  --mode  Set mode\n  --model  Set model", "--mode") {
		t.Fatal("expected exact --mode match")
	}
	if HelpContainsFlag("  --model  Set model", "--mode") {
		t.Fatal("--model must not falsely satisfy --mode")
	}
	if !HelpContainsFlag("  --model=<value>  Model to use", "--model") {
		t.Fatal("expected --model=<value> to match --model")
	}
	if !HelpContainsFlag("  --allowedTools, --allowed-tools <tools...>", "--allowedTools") {
		t.Fatal("expected comma-delimited --allowedTools to match")
	}

	agy, err := NewHarnessAdapter("agy", "/usr/bin/agy", nil)
	if err != nil {
		t.Fatal(err)
	}
	goodHelp := "  --mode\n  --output-format\n  --model\n  --settings\n  --print\n"
	if err := VerifyHarnessFlags(agy, goodHelp); err != nil {
		t.Fatalf("expected valid agy help to pass, got: %v", err)
	}
	missingModeHelp := "  --output-format\n  --model\n  --settings\n  --print\n"
	if err := VerifyHarnessFlags(agy, missingModeHelp); err == nil {
		t.Fatal("expected missing --mode to fail VerifyHarnessFlags")
	}

	// Verify anti-hijack structural checker catches every buggy agy argv ordering.
	for _, bad := range [][]string{
		{"--print", "--mode", "auto", "--output-format", "json", "hi"},
		{"--print=hi", "--mode", "auto", "--output-format", "json"},
		{"--output-format", "json", "--print=hi"},
		{"--mode", "auto", "--output-format", "json"},
	} {
		if err := verifyAgyArgvStructure(bad); err == nil {
			t.Fatalf("expected verifyAgyArgvStructure to reject %q", bad)
		}
	}
}

func TestHarnessBuildArgsMatchInstalledBinariesHelp(t *testing.T) {
	for _, name := range autoHarnessOrder {
		name := name
		t.Run(name, func(t *testing.T) {
			bin, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("harness binary %q not installed on PATH", name)
			}
			adapter, err := NewHarnessAdapter(name, bin, nil)
			if err != nil {
				t.Fatalf("NewHarnessAdapter(%q): %v", name, err)
			}

			probeArgs := HelpProbeArgs(adapter)
			helpText, runErr := runHelpWithIsolatedXDG(t, bin, probeArgs...)
			if runErr != nil {
				t.Fatalf("%s %s failed: %v\noutput:\n%s", name, strings.Join(probeArgs, " "), runErr, helpText)
			}
			if strings.TrimSpace(helpText) == "" {
				t.Fatalf("%s %s produced empty help output", name, strings.Join(probeArgs, " "))
			}

			// For subcommand-based harnesses (e.g. codex exec, opencode run),
			// also confirm top-level --help lists the subcommand itself.
			if len(probeArgs) > 1 {
				topHelp, topErr := runHelpWithIsolatedXDG(t, bin, "--help")
				if topErr != nil {
					t.Fatalf("%s --help failed: %v\noutput:\n%s", name, topErr, topHelp)
				}
				if !strings.Contains(topHelp, probeArgs[0]) {
					t.Fatalf("%s --help missing subcommand %q", name, probeArgs[0])
				}
			}

			if err := VerifyHarnessFlags(adapter, helpText); err != nil {
				t.Fatalf("flag contract mismatch against real %s binary: %v", name, err)
			}

			// Explicit anti-hijack contract assertion for agy: attached --print=<prompt>
			// must appear strictly after --mode auto, even when prompt starts with "--mode".
			if name == "agy" {
				argv, stdin := adapter.BuildArgs(HarnessRequest{
					SystemPrompt: "rules",
					Prompt:       "--mode plan do not hijack",
					Model:        "gemini-2.5-pro",
					WardenMode:   WardenEnforce,
					WardenHooks:  `{"hooks":{}}`,
				})
				if stdin != "" {
					t.Fatalf("agy should pass prompt via attached --print=, not stdin: %q", stdin)
				}
				if err := verifyAgyArgvStructure(argv); err != nil {
					t.Fatalf("agy anti-hijack check failed: %v", err)
				}
			}

			// Claude Code hides --max-turns from --help while still parsing it in CLI args;
			// verify against the real binary parser that --max-turns is recognized (not unknown).
			if name == "claude" {
				out, _ := runHelpWithIsolatedXDG(t, bin, "--max-turns", "not-a-number")
				if strings.Contains(out, "unknown option") || !strings.Contains(out, "--max-turns") {
					t.Fatalf("real claude binary did not recognize --max-turns:\n%s", out)
				}
			}
		})
	}
}
