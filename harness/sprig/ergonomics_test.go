package sprig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestBareSprigTTYOpensChatVsPipedStdin(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	// 1. Interactive TTY with no args enters chat (reads line by line, /exit quits).
	var out, errb bytes.Buffer
	cli := &CLI{
		Version:     "1.0",
		StdinIsTTY:  boolPtr(true),
		StderrIsTTY: boolPtr(true),
		NewModel: func(ModelOptions) (Model, error) {
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "chat-reply"}}}, nil
		},
	}
	code := cli.Run([]string{}, strings.NewReader("hello chat\n/exit\n"), &out, &errb)
	if code != 0 {
		t.Fatalf("bare TTY sprig exit=%d stderr=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "chat-reply") {
		t.Fatalf("bare TTY sprig should run chat loop, stdout=%q", out.String())
	}
	if !strings.Contains(errb.String(), "you> ") {
		t.Fatalf("interactive chat should prompt on TTY stderr, got %q", errb.String())
	}

	// 2. Non-TTY empty piped stdin returns exit 2 with concise usage.
	out.Reset()
	errb.Reset()
	cliNonTTY := &CLI{
		Version:     "1.0",
		StdinIsTTY:  boolPtr(false),
		StderrIsTTY: boolPtr(false),
		NewModel:    cli.NewModel,
	}
	code = cliNonTTY.Run([]string{}, strings.NewReader(""), &out, &errb)
	if code != 2 {
		t.Fatalf("empty piped stdin want exit 2, got %d stderr=%q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "sprig --help") {
		t.Fatalf("empty piped stdin stderr=%q", errb.String())
	}

	// 3. Non-TTY piped stdin with content runs the task.
	out.Reset()
	errb.Reset()
	code = cliNonTTY.Run([]string{}, strings.NewReader("summarize this"), &out, &errb)
	if code != 0 || strings.TrimSpace(out.String()) != "chat-reply" {
		t.Fatalf("piped stdin task: code=%d out=%q err=%q", code, out.String(), errb.String())
	}

	// 4. Piped stdin + prompt argument attaches stdin as context.
	var seenPrompt string
	cliCtx := &CLI{
		Version:    "1.0",
		StdinIsTTY: boolPtr(false),
		NewModel: func(ModelOptions) (Model, error) {
			return &capturePromptModel{reply: "reviewed", captured: &seenPrompt}, nil
		},
	}
	out.Reset()
	errb.Reset()
	code = cliCtx.Run([]string{"review diff"}, strings.NewReader("+added line\n"), &out, &errb)
	if code != 0 || !strings.Contains(seenPrompt, "+added line") || !strings.Contains(seenPrompt, "review diff") {
		t.Fatalf("piped context missing: code=%d prompt=%q", code, seenPrompt)
	}
}

type capturePromptModel struct {
	reply    string
	captured *string
}

func (m *capturePromptModel) Next(h []Message) (Message, error) {
	if len(h) > 0 {
		*m.captured = h[len(h)-1].Text
	}
	return Message{Role: "assistant", Text: m.reply}, nil
}

func TestLiteralSeparatorEscapesSubcommands(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var seen string
	cli := &CLI{
		Version: "1.0",
		NewModel: func(ModelOptions) (Model, error) {
			return &capturePromptModel{reply: "ok", captured: &seen}, nil
		},
	}
	var out, errb bytes.Buffer
	code := cli.Run([]string{"--", "chat about Go"}, strings.NewReader(""), &out, &errb)
	if code != 0 || seen != "chat about Go" {
		t.Fatalf("expected literal prompt 'chat about Go', got code=%d seen=%q err=%q", code, seen, errb.String())
	}
}

func TestGroupedHelpFitsOneScreenAndHasAdvanced(t *testing.T) {
	var out, errb bytes.Buffer
	code := (&CLI{Version: "1.0"}).Run([]string{"--help"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("--help exit=%d", code)
	}
	help := out.String()
	for _, want := range []string{
		"Run & Routing:",
		"Safety & Context:",
		"Output:",
		"--route MODE",
		"--warden MODE",
		"--pando MODE",
		"--room NAME",
		"-s, --silent",
		"sprig help advanced",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("--help missing %q:\n%s", want, help)
		}
	}
	lines := strings.Split(strings.TrimRight(help, "\n"), "\n")
	if len(lines) > 38 {
		t.Fatalf("primary --help should fit one screen (<=38 lines), got %d lines", len(lines))
	}

	out.Reset()
	code = (&CLI{Version: "1.0"}).Run([]string{"help", "advanced"}, strings.NewReader(""), &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "--warden-cmd") || !strings.Contains(out.String(), "--session-dir") {
		t.Fatalf("help advanced failed: code=%d out=%q", code, out.String())
	}
}

func TestAutoRoutePinningAcrossResume(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	// Session 1: only opencode is available -> --route auto picks opencode and pins it.
	probe1 := probeFrom(map[string]bool{"opencode": true}, nil)
	var firstOpts ModelOptions
	cli1 := &CLI{
		Version:    "1.0",
		RouteProbe: &probe1,
		NewModel: func(o ModelOptions) (Model, error) {
			firstOpts = o
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "turn1"}}}, nil
		},
	}
	var out, errb bytes.Buffer
	if code := cli1.Run([]string{"--session", "pinned1", "first question"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("turn 1 exit=%d err=%q", code, errb.String())
	}
	if firstOpts.Wire != "opencode" {
		t.Fatalf("want auto wire opencode, got %q", firstOpts.Wire)
	}

	// Session 2 (resume): agy is now ALSO available, which normally beats opencode in auto order.
	// Resuming without explicit --route must stay pinned on opencode!
	allowAgy(t)
	probe2 := probeFrom(map[string]bool{"agy": true, "opencode": true}, nil)
	var secondOpts ModelOptions
	cli2 := &CLI{
		Version:    "1.0",
		RouteProbe: &probe2,
		NewModel: func(o ModelOptions) (Model, error) {
			secondOpts = o
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "turn2"}}}, nil
		},
	}
	out.Reset()
	errb.Reset()
	if code := cli2.Run([]string{"--resume", "pinned1", "second question"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("turn 2 exit=%d err=%q", code, errb.String())
	}
	if secondOpts.Wire != "opencode" {
		t.Fatalf("resumed session must stay pinned to opencode, got %q", secondOpts.Wire)
	}

	// Session 3 (resume with explicit --route agy): explicit flag overrides the pin.
	var thirdOpts ModelOptions
	cli3 := &CLI{
		Version:    "1.0",
		RouteProbe: &probe2,
		NewModel: func(o ModelOptions) (Model, error) {
			thirdOpts = o
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "turn3"}}}, nil
		},
	}
	out.Reset()
	errb.Reset()
	if code := cli3.Run([]string{"--resume", "pinned1", "--route", "agy", "third question"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("turn 3 exit=%d err=%q", code, errb.String())
	}
	if thirdOpts.Wire != "agy" {
		t.Fatalf("explicit --route must override pin, got %q", thirdOpts.Wire)
	}
}

func TestTTYStatusLineAndSilenceAndNoColor(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	probe := probeFrom(map[string]bool{"claude": true}, nil)
	cli := &CLI{
		Version:     "1.0",
		RouteProbe:  &probe,
		StdinIsTTY:  boolPtr(false),
		StderrIsTTY: boolPtr(true),
		NewModel: func(ModelOptions) (Model, error) {
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "pure-answer"}}}, nil
		},
	}
	var out, errb bytes.Buffer
	code := cli.Run([]string{"hello"}, strings.NewReader(""), &out, &errb)
	if code != 0 || strings.TrimSpace(out.String()) != "pure-answer" {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "sprig: finding backend...") || !strings.Contains(errb.String(), "warden enforce") {
		t.Fatalf("expected TTY stderr status lines, got %q", errb.String())
	}

	// --silent suppresses TTY status lines.
	out.Reset()
	errb.Reset()
	code = cli.Run([]string{"-s", "hello"}, strings.NewReader(""), &out, &errb)
	if code != 0 || strings.Contains(errb.String(), "finding backend") {
		t.Fatalf("-s must suppress status lines, got %q", errb.String())
	}

	// --json suppresses TTY status lines and keeps stdout pure JSON.
	out.Reset()
	errb.Reset()
	code = cli.Run([]string{"--json", "hello"}, strings.NewReader(""), &out, &errb)
	if code != 0 || strings.Contains(errb.String(), "finding backend") {
		t.Fatalf("--json must suppress status lines, got stderr=%q", errb.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc["answer"] != "pure-answer" {
		t.Fatalf("--json stdout invalid: %q", out.String())
	}

	// NO_COLOR strips ANSI escapes from stderr status lines.
	t.Setenv("NO_COLOR", "1")
	out.Reset()
	errb.Reset()
	code = cli.Run([]string{"hello"}, strings.NewReader(""), &out, &errb)
	if code != 0 || strings.Contains(errb.String(), "\x1b[") {
		t.Fatalf("NO_COLOR must disable ANSI escapes, got %q", errb.String())
	}
}

func TestWardenModesAndExitCode3(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	// 1. --warden=audit passes --mode=audit to the warden command.
	argsLog := filepath.Join(t.TempDir(), "warden_args.txt")
	auditStub := stub(t, `echo "$@" > `+argsLog+`; exit 0`)
	modelCall := &recordModel{turns: []Message{
		{Role: "assistant", Calls: []ToolCall{{ID: "c1", Name: "bash", Input: map[string]any{"cmd": "echo hi"}}}},
		{Role: "assistant", Text: "audited"},
	}}
	cliAudit := &CLI{
		Version:  "1.0",
		NewModel: func(ModelOptions) (Model, error) { return modelCall, nil },
	}
	var out, errb bytes.Buffer
	code := cliAudit.Run([]string{"--warden=audit", "--warden-cmd", auditStub, "run"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("--warden=audit exit=%d err=%q", code, errb.String())
	}
	gotArgs, _ := os.ReadFile(argsLog)
	if !strings.Contains(string(gotArgs), "--mode=audit") {
		t.Fatalf("warden command must receive --mode=audit, got %q", string(gotArgs))
	}

	// 2. --warden=enforce denial returns exit code 3.
	denyStub := stub(t, `echo 'openDaisugi warden: DENIED - blocked by policy' 1>&2; exit 2`)
	modelDeny := &recordModel{turns: []Message{
		{Role: "assistant", Calls: []ToolCall{{ID: "c1", Name: "bash", Input: map[string]any{"cmd": "rm -rf /"}}}},
		{Role: "assistant", Text: "refused"},
	}}
	cliDeny := &CLI{
		Version:  "1.0",
		NewModel: func(ModelOptions) (Model, error) { return modelDeny, nil },
	}
	out.Reset()
	errb.Reset()
	code = cliDeny.Run([]string{"--warden=enforce", "--warden-cmd", denyStub, "danger"}, strings.NewReader(""), &out, &errb)
	if code != 3 {
		t.Fatalf("warden denial must return exit code 3, got %d stderr=%q", code, errb.String())
	}

	// 3. --warden=off prints warning and allows.
	out.Reset()
	errb.Reset()
	code = newCLI("ok").Run([]string{"--warden=off", "say ok"}, strings.NewReader(""), &out, &errb)
	if code != 0 || !strings.Contains(errb.String(), "--warden=off") {
		t.Fatalf("--warden=off: code=%d stderr=%q", code, errb.String())
	}

	// 4. Invalid --warden mode exits 2.
	out.Reset()
	errb.Reset()
	code = newCLI("ok").Run([]string{"--warden=bogus", "say ok"}, strings.NewReader(""), &out, &errb)
	if code != 2 {
		t.Fatalf("invalid --warden mode must exit 2, got %d", code)
	}
}

func TestXDGDefaultSessionListAndResume(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_STATE_HOME", xdg)

	var out, errb bytes.Buffer
	if code := newCLI("first").Run([]string{"--session", "sess01", "hello world"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("run exit=%d err=%q", code, errb.String())
	}

	sessDir := filepath.Join(xdg, "sprig", "sessions")
	fi, err := os.Stat(sessDir)
	if err != nil {
		t.Fatalf("default XDG session dir not created: %v", err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("session dir mode = %o, want 0700", fi.Mode().Perm())
	}

	// sprig list --json returns the saved session.
	out.Reset()
	errb.Reset()
	if code := newCLI("").Run([]string{"list", "--json"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("list --json exit=%d err=%q", code, errb.String())
	}
	var listDoc struct {
		Sessions []SessionMeta `json:"sessions"`
	}
	if err := json.Unmarshal(out.Bytes(), &listDoc); err != nil {
		t.Fatalf("list --json decode: %v (%q)", err, out.String())
	}
	if len(listDoc.Sessions) != 1 || listDoc.Sessions[0].ID != "sess01" {
		t.Fatalf("unexpected sessions: %+v", listDoc.Sessions)
	}

	// sprig resume picks latest session in cwd with zero extra flags.
	var gotHist []Message
	cliResume := &CLI{
		Version: "1.0",
		NewModel: func(ModelOptions) (Model, error) {
			return &captureHistoryModel{reply: "resumed-ok", captured: &gotHist}, nil
		},
	}
	out.Reset()
	errb.Reset()
	if code := cliResume.Run([]string{"resume"}, strings.NewReader("follow up\n/exit\n"), &out, &errb); code != 0 {
		t.Fatalf("sprig resume exit=%d err=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "resumed-ok") || !containsUserMsg(gotHist, "hello world") {
		t.Fatalf("resume failed to carry history: out=%q hist=%+v", out.String(), gotHist)
	}
}

func TestRoomCLILsPostViewAndWatch(t *testing.T) {
	roomsDir := filepath.Join(t.TempDir(), "rooms")
	t.Setenv("OPENDAISUGI_ROOMS_DIR", roomsDir)

	var out, errb bytes.Buffer
	// 1. Empty room ls succeeds.
	if code := (&CLI{Version: "1.0"}).Run([]string{"room", "ls"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("room ls empty exit=%d err=%q", code, errb.String())
	}

	// 2. Post creates room and writes canonical Willow event.
	out.Reset()
	errb.Reset()
	if code := (&CLI{Version: "1.0"}).Run([]string{"room", "release-qa", "all tests green"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("room post exit=%d err=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "all tests green") {
		t.Fatalf("room post stdout=%q", out.String())
	}

	// 3. room ls --json lists release-qa with 1 event.
	out.Reset()
	errb.Reset()
	if code := (&CLI{Version: "1.0"}).Run([]string{"room", "ls", "--json"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("room ls --json exit=%d err=%q", code, errb.String())
	}
	var doc struct {
		Rooms []RoomSummary `json:"rooms"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Rooms) != 1 || doc.Rooms[0].Name != "release-qa" || doc.Rooms[0].Events != 1 {
		t.Fatalf("unexpected room ls --json: %q err=%v", out.String(), err)
	}

	// 4. room <name> --watch --watch-polls 1 exits cleanly after showing events.
	out.Reset()
	errb.Reset()
	if code := (&CLI{Version: "1.0"}).Run([]string{"room", "release-qa", "--watch", "--interval", "5ms", "--watch-polls", "1"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("room watch exit=%d err=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "all tests green") {
		t.Fatalf("room watch stdout=%q", out.String())
	}
}

func TestDoctorChecksAndFixHints(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	// 1. All missing -> exits 1 with actionable fix hints.
	emptyProbe := probeFrom(nil, map[string]string{"SPRIG_LOCAL_BASE_URL": "http://127.0.0.1:1/v1"})
	var out, errb bytes.Buffer
	code := (&CLI{Version: "1.0", RouteProbe: &emptyProbe}).Run([]string{"doctor"}, strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Fatalf("doctor with missing backends/warden want exit 1, got %d", code)
	}
	if !strings.Contains(out.String(), "fix:") || !strings.Contains(out.String(), "daisugi") {
		t.Fatalf("doctor output missing fix hints:\n%s", out.String())
	}

	// 2. Backend + daisugi present -> exits 0 and --json is valid.
	okProbe := probeFrom(map[string]bool{"claude": true, "daisugi": true}, map[string]string{"SPRIG_LOCAL_BASE_URL": "http://127.0.0.1:1/v1"})
	out.Reset()
	errb.Reset()
	code = (&CLI{Version: "1.0", RouteProbe: &okProbe}).Run([]string{"doctor", "--json"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("doctor with claude+daisugi want exit 0, got %d out=%q", code, out.String())
	}
	var doc struct {
		Checks []DoctorCheck `json:"checks"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Checks) < 5 {
		t.Fatalf("doctor --json invalid: %q err=%v", out.String(), err)
	}
}

func TestParsePandoMode(t *testing.T) {
	if _, _, off, err := parsePandoMode("off"); err != nil || !off {
		t.Fatalf("off: off=%v err=%v", off, err)
	}
	if st, ro, off, err := parsePandoMode("read"); err != nil || st != "" || !ro || off {
		t.Fatalf("read: st=%q ro=%v off=%v err=%v", st, ro, off, err)
	}
	if st, ro, off, err := parsePandoMode("work:write"); err != nil || st != "work" || ro || off {
		t.Fatalf("work:write: st=%q ro=%v off=%v err=%v", st, ro, off, err)
	}
	if _, _, _, err := parsePandoMode("bogus"); err == nil {
		t.Fatal("bogus must fail")
	}
}
