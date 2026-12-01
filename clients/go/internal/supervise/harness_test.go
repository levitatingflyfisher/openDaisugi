package supervise

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/pando"
)

func writeFakeBin(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWardenModeTriState(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want WardenMode
		rank int
		ok   bool
	}{
		{"off", WardenOff, 0, true},
		{"audit", WardenAudit, 1, true},
		{"enforce", WardenEnforce, 2, true},
		{"", "", -1, false},
		{"warn", "", -1, false},
	} {
		got, err := ParseWardenMode(tc.raw)
		if (err == nil) != tc.ok {
			t.Fatalf("ParseWardenMode(%q): got (%q, %v), want ok=%v", tc.raw, got, err, tc.ok)
		}
		if tc.ok && (got != tc.want || got.Rank() != tc.rank || !got.Valid()) {
			t.Fatalf("WardenMode(%q): got %q rank %d", tc.raw, got, got.Rank())
		}
	}
	if StrictestWardenMode(WardenOff, WardenAudit) != WardenAudit ||
		StrictestWardenMode(WardenAudit, WardenEnforce) != WardenEnforce ||
		StrictestWardenMode(WardenEnforce, WardenOff) != WardenEnforce {
		t.Fatal("StrictestWardenMode violated off < audit < enforce")
	}
}

func TestHarnessBuildArgsAllAdapters(t *testing.T) {
	hooks := `{"hooks":{"PreToolUse":[{"command":"daisugi warden check --mode audit"}]}}`

	t.Run("agy omits model when empty and respects warden mode", func(t *testing.T) {
		a, err := NewHarnessAdapter("agy", "/usr/bin/agy", nil)
		if err != nil {
			t.Fatal(err)
		}
		argvOff, stdinOff := a.BuildArgs(HarnessRequest{
			SystemPrompt: "sys",
			Prompt:       "hi",
			Model:        "",
			WardenMode:   WardenOff,
			WardenHooks:  hooks,
		})
		if stdinOff != "" {
			t.Fatalf("unexpected stdin %q", stdinOff)
		}
		wantOff := []string{"--mode", "auto", "--output-format", "json", "--print=sys\n\nhi"}
		if !reflect.DeepEqual(argvOff, wantOff) {
			t.Fatalf("agy off argv = %q, want %q", argvOff, wantOff)
		}
		argvAudit, _ := a.BuildArgs(HarnessRequest{
			Prompt:      "hi",
			Model:       "gemini-2.5-pro",
			WardenMode:  WardenAudit,
			WardenHooks: hooks,
		})
		// No live test has shown agy run a warden hook from --settings
		// (the security review, 1 Dec 2026), and agy exits on a settings key it does not
		// know, so no hooks are passed and enforce refuses agy.
		wantAudit := []string{"--mode", "auto", "--output-format", "json", "--model", "gemini-2.5-pro", "--print=hi"}
		if !reflect.DeepEqual(argvAudit, wantAudit) {
			t.Fatalf("agy audit argv = %q, want %q", argvAudit, wantAudit)
		}
		if a.Capabilities().WardenSettings {
			t.Fatal("agy claims warden hook support that no live test has shown")
		}
	})

	t.Run("claude preserves flags and omits settings under WardenOff", func(t *testing.T) {
		a, err := NewHarnessAdapter("claude", "/usr/bin/claude", nil)
		if err != nil {
			t.Fatal(err)
		}
		argvOff, stdin := a.BuildArgs(HarnessRequest{
			SystemPrompt: "sys",
			Prompt:       "turn",
			Model:        "sonnet",
			Tools:        []string{"Read"},
			OnlyTools:    true,
			NoMCP:        true,
			MaxTurns:     4,
			WardenMode:   WardenOff,
			WardenHooks:  hooks,
		})
		if stdin != "turn" {
			t.Fatalf("claude stdin = %q, want %q", stdin, "turn")
		}
		joined := strings.Join(argvOff, " ")
		if strings.Contains(joined, "--settings") {
			t.Fatalf("WardenOff leaked --settings: %q", argvOff)
		}
		if !strings.Contains(joined, "--model sonnet") || !strings.Contains(joined, "--system-prompt sys") {
			t.Fatalf("claude argv missing expected flags: %q", argvOff)
		}
		argvEnforce, _ := a.BuildArgs(HarnessRequest{
			Prompt:      "turn",
			WardenMode:  WardenEnforce,
			WardenHooks: hooks,
		})
		if !strings.Contains(strings.Join(argvEnforce, " "), "--settings "+hooks) {
			t.Fatalf("WardenEnforce missing --settings: %q", argvEnforce)
		}
	})

	t.Run("codex omits model when empty and prepends system prompt", func(t *testing.T) {
		a, err := NewHarnessAdapter("codex", "/usr/bin/codex", nil)
		if err != nil {
			t.Fatal(err)
		}
		argv, _ := a.BuildArgs(HarnessRequest{SystemPrompt: "rules", Prompt: "task"})
		want := []string{"exec", "--skip-git-repo-check", "rules\n\ntask"}
		if !reflect.DeepEqual(argv, want) {
			t.Fatalf("codex argv = %q, want %q", argv, want)
		}
		argvM, _ := a.BuildArgs(HarnessRequest{Prompt: "task", Model: "o4-mini"})
		wantM := []string{"exec", "--skip-git-repo-check", "--model", "o4-mini", "task"}
		if !reflect.DeepEqual(argvM, wantM) {
			t.Fatalf("codex model argv = %q, want %q", argvM, wantM)
		}
	})

	t.Run("pi and omp use native --system-prompt and omit empty model", func(t *testing.T) {
		for _, name := range []string{"pi", "omp"} {
			a, err := NewHarnessAdapter(name, "/usr/bin/"+name, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !a.Capabilities().SystemPrompt {
				t.Fatalf("%s should declare SystemPrompt capability", name)
			}
			argv, _ := a.BuildArgs(HarnessRequest{SystemPrompt: "rules", Prompt: "task"})
			want := []string{"-p", "--system-prompt", "rules", "--", "task"}
			if !reflect.DeepEqual(argv, want) {
				t.Fatalf("%s argv = %q, want %q", name, argv, want)
			}
		}
	})

	t.Run("opencode omits empty model and prepends system prompt", func(t *testing.T) {
		a, err := NewHarnessAdapter("opencode", "/usr/bin/opencode", nil)
		if err != nil {
			t.Fatal(err)
		}
		argv, _ := a.BuildArgs(HarnessRequest{SystemPrompt: "rules", Prompt: "task"})
		want := []string{"run", "rules\n\ntask"}
		if !reflect.DeepEqual(argv, want) {
			t.Fatalf("opencode argv = %q, want %q", argv, want)
		}
	})

	t.Run("custom substitutes prompt token or appends trailing arg with no shell", func(t *testing.T) {
		a, err := NewHarnessAdapter("custom", "", []string{"/bin/echo", "--flag", "{prompt}"})
		if err != nil {
			t.Fatal(err)
		}
		argv, _ := a.BuildArgs(HarnessRequest{SystemPrompt: "sys", Prompt: "p; rm -rf /"})
		want := []string{"--flag", "sys\n\np; rm -rf /"}
		if !reflect.DeepEqual(argv, want) {
			t.Fatalf("custom token argv = %q, want %q", argv, want)
		}
		a2, err := NewHarnessAdapter("custom", "", []string{"/bin/echo", "--flag"})
		if err != nil {
			t.Fatal(err)
		}
		argv2, _ := a2.BuildArgs(HarnessRequest{Prompt: "hello"})
		want2 := []string{"--flag", "hello"}
		if !reflect.DeepEqual(argv2, want2) {
			t.Fatalf("custom append argv = %q, want %q", argv2, want2)
		}
		if err := ValidateCustomArgv(nil); err == nil {
			t.Fatal("expected error for empty custom argv")
		}
		if err := ValidateCustomArgv([]string{"/bin/echo", "bad\x00arg"}); err == nil {
			t.Fatal("expected error for NUL byte in custom argv")
		}
	})
}

func TestResolveAutoHarnessPathPrecedence(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()
	writeFakeBin(t, first, "claude", "exit 0\n")
	writeFakeBin(t, second, "agy", "exit 0\n")

	// Earlier PATH directory wins over later system directory.
	name, bin, err := ResolveAutoHarness(first+string(os.PathListSeparator)+second, nil)
	if err != nil || name != "claude" || bin != filepath.Join(first, "claude") {
		t.Fatalf("got (%q, %q, %v), want claude from first", name, bin, err)
	}

	// Same directory picks claude over codex.
	writeFakeBin(t, first, "codex", "exit 0\n")
	name, bin, err = ResolveAutoHarness(first+string(os.PathListSeparator)+second, nil)
	if err != nil || name != "claude" || bin != filepath.Join(first, "claude") {
		t.Fatalf("got (%q, %q, %v), want claude from first", name, bin, err)
	}
}

// allowAgy lets one test run the turn behind the hold, on its fake agy.
func allowAgy(t *testing.T) {
	t.Helper()
	agyHeld = false
	t.Cleanup(func() { agyHeld = pando.AgyHeld })
}

// agy is switched off as a harness: auto passes it, and its name, a custom
// argv and a ready adapter are each refused with the reason. Nothing starts.
func TestAgyIsHeldAsAHarness(t *testing.T) {
	dir, later := t.TempDir(), t.TempDir()
	started := filepath.Join(dir, "started")
	fake := filepath.Join(dir, "agy")
	writeFakeBin(t, dir, "agy", ": > '"+started+"'\n")
	lookPath := func(name string) (string, error) {
		if name == "agy" {
			return fake, nil
		}
		return "", os.ErrNotExist
	}
	for _, path := range []string{dir, ""} {
		for _, name := range []string{"auto", ""} {
			if a, err := LookupHarness(name, nil, path, lookPath); err == nil {
				t.Errorf("harness %q on PATH %q picked %s", name, path, a.Name())
			}
		}
	}
	writeFakeBin(t, later, "opencode", "exit 0\n")
	if a, err := LookupHarness("auto", nil, dir+string(os.PathListSeparator)+later, lookPath); err != nil || a.Name() != "opencode" {
		t.Errorf("auto: %v %v", a, err)
	}
	for name, argv := range map[string][]string{"agy": nil, "custom": {"agy", "{prompt}"}} {
		if _, err := LookupHarness(name, argv, dir, lookPath); err == nil || err.Error() != pando.AgyHeldReason {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, argv := range map[string][]string{"agy": nil, "custom": {fake, "{prompt}"}} {
		ad, err := NewHarnessAdapter(name, fake, argv)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ad.Run(t.Context(), HarnessRequest{Prompt: "hi", TimeoutS: 5}); err == nil || !strings.Contains(err.Error(), pando.AgyHeldReason) {
			t.Errorf("run %s: %v", name, err)
		}
	}
	res, err := (&Agentic{Runtime: "agy", WardenMode: WardenOff, Self: "/opt/daisugi", TempDir: dir,
		Environ: []string{"PATH=" + dir}, LookPath: lookPath}).Run(agenticStep(dir, []string{"Read"}, nil), 30, 4096)
	if err != nil || res.RC != 1 || !strings.Contains(res.Stdout, pando.AgyHeldReason) {
		t.Errorf("agentic step: %+v %v", res, err)
	}
	if _, err := os.Stat(started); !os.IsNotExist(err) {
		t.Fatalf("agy was started: %v", err)
	}
	allowAgy(t)
	if a, err := LookupHarness("agy", nil, dir, lookPath); err != nil || a.Name() != "agy" {
		t.Errorf("without the hold: %v %v", a, err)
	}
}

func TestAgenticTriStateWardenAndNonClaudeHarnesses(t *testing.T) {
	allowAgy(t)
	ws, tmp, binDir := t.TempDir(), t.TempDir(), t.TempDir()
	env := agenticEnvelope(t, "env_p", []string{ws + "/**"}, false)

	// Fake agy script that logs its argv and prints JSON output with usage.
	agyArgs := filepath.Join(tmp, "agy.args")
	agyJSON, _ := json.Marshal(map[string]any{
		"result": "agy-ok",
		"usage":  map[string]int{"input_tokens": 12, "output_tokens": 8},
	})
	writeFakeBin(t, binDir, "agy", "printf '%s\\n' \"$@\" > "+agyArgs+"\nprintf '%s' '"+string(agyJSON)+"'\n")

	// Fake codex script that prints plain text and logs argv.
	codexArgs := filepath.Join(tmp, "codex.args")
	writeFakeBin(t, binDir, "codex", "printf '%s\\n' \"$@\" > "+codexArgs+"\nprintf 'codex-ok\\n'\n")

	look := func(name string) (string, error) {
		p := filepath.Join(binDir, name)
		if _, err := os.Stat(p); err != nil {
			return "", err
		}
		return p, nil
	}

	// 1. agy under WardenOff: no envelope needed, no --settings, no --model.
	var gotIn, gotOut int64
	aOff := &Agentic{
		Runtime:    "agy",
		WardenMode: WardenOff,
		Self:       "/opt/daisugi",
		TempDir:    tmp,
		Environ:    []string{"PATH=" + binDir},
		LookPath:   look,
		OnUsage: func(in, _, _, out int64) {
			gotIn, gotOut = in, out
		},
	}
	res, err := aOff.Run(agenticStep(ws, []string{"Read"}, nil), 30, 4096)
	if err != nil || res.RC != 0 || res.Stdout != "agy-ok" || gotIn != 12 || gotOut != 8 {
		t.Fatalf("agy off: res=%+v err=%v usage=(%d,%d)", res, err, gotIn, gotOut)
	}
	rawAgyOff, _ := os.ReadFile(agyArgs)
	if strings.Contains(string(rawAgyOff), "--settings") || strings.Contains(string(rawAgyOff), "--model") {
		t.Fatalf("agy off leaked --settings or --model:\n%s", rawAgyOff)
	}

	// 2. agy under WardenAudit: runs, with no --settings. No live test has
	// shown agy run a warden hook (the security review, 1 Dec 2026).
	aAudit := &Agentic{
		Envelope:   env,
		Runtime:    "agy",
		WardenMode: WardenAudit,
		Self:       "/opt/daisugi",
		TempDir:    tmp,
		Environ:    []string{"PATH=" + binDir},
		LookPath:   look,
	}
	res, err = aAudit.Run(agenticStep(ws, []string{"Read"}, nil), 30, 4096)
	if err != nil || res.RC != 0 || res.Stdout != "agy-ok" {
		t.Fatalf("agy audit: res=%+v err=%v", res, err)
	}
	rawAgyAudit, _ := os.ReadFile(agyArgs)
	if strings.Contains(string(rawAgyAudit), "--settings") {
		t.Fatalf("agy audit was given hooks it is not shown to run:\n%s", rawAgyAudit)
	}

	// 3. agy under WardenEnforce: fail-closed refusal, as codex.
	aEnf := &Agentic{
		Envelope:   env,
		Runtime:    "agy",
		WardenMode: WardenEnforce,
		Self:       "/opt/daisugi",
		TempDir:    tmp,
		Environ:    []string{"PATH=" + binDir},
		LookPath:   look,
	}
	res, err = aEnf.Run(agenticStep(ws, []string{"Read"}, nil), 30, 4096)
	if err != nil || res.RC != 1 || !strings.Contains(res.Stdout, "warden_mode=enforce") {
		t.Fatalf("agy enforce should fail closed: res=%+v err=%v", res, err)
	}

	// 4. codex under WardenEnforce: fail-closed refusal (no hook support).
	cEnf := &Agentic{
		Envelope:   env,
		Runtime:    "codex",
		WardenMode: WardenEnforce,
		Self:       "/opt/daisugi",
		TempDir:    tmp,
		Environ:    []string{"PATH=" + binDir},
		LookPath:   look,
	}
	res, err = cEnf.Run(agenticStep(ws, []string{"Read"}, nil), 30, 4096)
	if err != nil || res.RC != 1 || !strings.Contains(res.Stdout, "warden_mode=enforce") {
		t.Fatalf("codex enforce should fail closed: res=%+v err=%v", res, err)
	}

	// 5. codex under WardenOff: succeeds without envelope or --model.
	cOff := &Agentic{
		Runtime:    "codex",
		WardenMode: WardenOff,
		Self:       "/opt/daisugi",
		TempDir:    tmp,
		Environ:    []string{"PATH=" + binDir},
		LookPath:   look,
	}
	res, err = cOff.Run(agenticStep(ws, []string{"Read"}, nil), 30, 4096)
	if err != nil || res.RC != 0 || res.Stdout != "codex-ok" {
		t.Fatalf("codex off: res=%+v err=%v", res, err)
	}
	rawCodex, _ := os.ReadFile(codexArgs)
	if strings.Contains(string(rawCodex), "--model") {
		t.Fatalf("codex off leaked --model:\n%s", rawCodex)
	}

	// 6. custom harness under WardenOff: executes directly without shell interpretation.
	customOut := filepath.Join(tmp, "custom.arg")
	customScript := writeFakeBin(t, binDir, "my-agent", "printf '%s' \"$2\" > "+customOut+"\nprintf 'custom-ok'\n")
	cust := &Agentic{
		Runtime:     "custom",
		HarnessArgv: []string{customScript, "--prompt", "{prompt}"},
		WardenMode:  WardenOff,
		Self:        "/opt/daisugi",
		TempDir:     tmp,
		Environ:     []string{"PATH=" + binDir},
		LookPath:    look,
	}
	step := agenticStep(ws, []string{"Read"}, nil)
	step.Set("prompt", "hello $(echo pwned)")
	res, err = cust.Run(step, 30, 4096)
	if err != nil || res.RC != 0 || res.Stdout != "custom-ok" {
		t.Fatalf("custom off: res=%+v err=%v", res, err)
	}
	gotArg, _ := os.ReadFile(customOut)
	if string(gotArg) != "hello $(echo pwned)" {
		t.Fatalf("custom prompt was shell-expanded: %q", gotArg)
	}

	// 7. Direct adapter Run smoke test for custom.
	ad, err := NewHarnessAdapter("custom", "", []string{customScript, "--prompt", "{prompt}"})
	if err != nil {
		t.Fatal(err)
	}
	hr, err := ad.Run(context.Background(), HarnessRequest{Workspace: ws, Prompt: "direct"})
	if err != nil || hr.Text != "custom-ok" {
		t.Fatalf("direct custom Run: %+v %v", hr, err)
	}
}
