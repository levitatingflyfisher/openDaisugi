package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTheStewardTableDefaultsToPaneMode(t *testing.T) {
	s, err := (Config{}).StewardSettings()
	if err != nil {
		t.Fatal(err)
	}
	if want := (StewardSettings{Store: "work"}); !reflect.DeepEqual(s, want) {
		t.Fatalf("settings = %+v, want %+v", s, want)
	}
}

func TestTheStewardTableReadsFromTheFileAndStaysOutWhenEmpty(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := Save(Config{Default: "claude"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(Path())
	if strings.Contains(string(b), "steward") {
		t.Fatalf("an empty steward table was written: %s", b)
	}
	in := Config{Steward: Steward{Mode: "pane", Dir: "/srv/steward"}}
	if err := Save(in); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := got.StewardSettings()
	if err != nil {
		t.Fatal(err)
	}
	want := StewardSettings{Store: "work", Dir: "/srv/steward"}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("settings = %+v, want %+v", s, want)
	}
}

func TestStewardValuesThatAreNotAllowedNameTheKey(t *testing.T) {
	for _, tc := range []struct {
		f    Steward
		want string
	}{
		{Steward{Mode: "wide"}, "mode"},
	} {
		_, err := (Config{Steward: tc.f}).StewardSettings()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: err = %v", tc.f, err)
		}
	}
}

func TestAnOldStewardTableWithCutKeysStillLoads(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	old := "[steward]\nmode = \"pane\"\ncalls = 3\nturn_timeout_s = 60\ncompactor_profile = \"desk\"\ncompactor_model = \"m1\"\n" +
		"turn_profile = \"desk\"\nturn_profiles = [\"\", \"desk\"]\nturn_model = \"opus\"\n"
	if err := os.WriteFile(Path(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := got.StewardSettings()
	if err != nil || s != (StewardSettings{Store: "work"}) {
		t.Fatalf("settings = %+v, err = %v", s, err)
	}
}

func TestOldForemanTableRefused(t *testing.T) { // names-ok: the old table
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "coppice"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "coppice", "coppice.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[foreman]\nmode = \"chat\"\n")                                                             // names-ok: the old table
	if _, _, err := Load(); err == nil || err.Error() != "coppice.toml: [foreman] is now [steward]" { // names-ok: the old table
		t.Fatalf("got %v", err)
	}
	write("gateway = \"http://127.0.0.1:8787\"\n")                                               // names-ok: the old key
	if _, _, err := Load(); err == nil || err.Error() != "coppice.toml: gateway is now router" { // names-ok: the old key
		t.Fatalf("got %v", err)
	}
	// A key of that name inside a table is that table's own, not the old top-level key.
	write("[plugin.x]\ngateway = \"y\"\n") // names-ok: the old key
	if _, _, err := Load(); err != nil {
		t.Fatalf("a key in a table is not the old key: %v", err)
	}
}

func TestTheStewardDirIsAbsoluteOrHomeRelative(t *testing.T) {
	home, _ := os.UserHomeDir()
	for in, want := range map[string]string{"/srv/st/": "/srv/st", "~/work/st": filepath.Join(home, "work/st")} {
		s, err := (Config{Steward: Steward{Dir: in}}).StewardSettings()
		if err != nil || s.Dir != want {
			t.Errorf("dir %q: %q, %v (want %q)", in, s.Dir, err, want)
		}
	}
	if _, err := (Config{Steward: Steward{Dir: "rel/dir"}}).StewardSettings(); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a relative dir was not refused: %v", err)
	}
}

func TestTrustedRootsDefaultToCodeAndThePinnedProjects(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err := Config{Projects: []string{"/srv/p"}}.TrustedRoots()
	if err != nil || strings.Join(got, ",") != filepath.Join(home, "code")+",/srv/p" {
		t.Fatalf("roots = %v, %v", got, err)
	}
	got, err = Config{Steward: Steward{TrustedRoots: []string{"~/work", "/data/src/"}}}.TrustedRoots()
	if err != nil || strings.Join(got, ",") != filepath.Join(home, "work")+",/data/src" {
		t.Fatalf("roots = %v, %v", got, err)
	}
	for _, bad := range []string{"/", "~", "~/", "rel/dir"} {
		if _, err := (Config{Steward: Steward{TrustedRoots: []string{bad}}}).TrustedRoots(); err == nil || !strings.Contains(err.Error(), "trusted_roots") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
}

// chatModeGone is the warning a config that still asks for chat mode gets.
const chatModeGone = `the steward's chat mode was removed; running mode = "pane"`

// The steward's ruling: an install must never stop the floor. A file that still
// says mode = "chat" loads, warns once, and runs the pane steward.
func TestAnOldChatModeLineWarnsOnceAndRunsPaneMode(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte("[steward]\nmode = \"chat\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	old := Warnings
	Warnings = &warn
	defer func() { Warnings = old }()
	for range 2 {
		c, ok, err := Load()
		if err != nil || !ok {
			t.Fatalf("Load = %v, %v", ok, err)
		}
		if c.Steward.Mode != StewardPane {
			t.Fatalf("mode = %q, want pane", c.Steward.Mode)
		}
		if _, err := c.StewardSettings(); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(warn.String(), chatModeGone); n != 1 {
		t.Fatalf("warned %d times: %q", n, warn.String())
	}
	if _, err := (Config{Steward: Steward{Mode: "chat"}}).StewardSettings(); err != nil {
		t.Fatalf("StewardSettings of a chat line = %v", err)
	}
}

func TestPaneModeLoadsAsBefore(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte("[steward]\nmode = \"pane\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load()
	if err != nil || !ok {
		t.Fatalf("Load = %v, %v", ok, err)
	}
	if _, err := got.StewardSettings(); err != nil {
		t.Fatal(err)
	}
}

func TestTheStewardStoreNamesAPandoStoreAndRefusesAll(t *testing.T) {
	s, err := (Config{Steward: Steward{Store: "home"}}).StewardSettings()
	if err != nil || s.Store != "home" {
		t.Fatalf("store = %q, %v", s.Store, err)
	}
	for _, bad := range []string{"all", "Work", "a/b"} {
		if _, err := (Config{Steward: Steward{Store: bad}}).StewardSettings(); err == nil {
			t.Fatalf("store %q must be refused", bad)
		}
	}
	_, err = (Config{Steward: Steward{Store: "all"}}).StewardSettings()
	if err == nil || !strings.Contains(err.Error(), "one store at a time") {
		t.Fatalf("all: %v", err)
	}
}

func TestStewardAndLeadHarnessResolution(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	in := Config{
		Default: "codex",
		Steward: Steward{Harness: "opencode", LeadHarness: "sprig"},
		Harness: map[string]Harness{
			"codex":    {Command: "codex"},
			"opencode": {Command: "opencode"},
			"sprig":    {Command: "sprig"},
		},
	}
	if err := Save(in); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load()
	if err != nil || !ok {
		t.Fatalf("Load = %v %v", ok, err)
	}
	st, err := got.StewardSettings()
	if err != nil {
		t.Fatal(err)
	}
	if st.Harness != "opencode" || st.LeadHarness != "sprig" {
		t.Fatalf("settings = %+v, want harness=opencode lead_harness=sprig", st)
	}
	if h, ok := got.StewardHarness(""); !ok || h != "opencode" {
		t.Fatalf("StewardHarness() = %q %v, want opencode", h, ok)
	}
	if h, ok := got.StewardHarness("gemini"); !ok || h != "gemini" {
		t.Fatalf("StewardHarness(gemini) = %q %v, want gemini", h, ok)
	}
	if h, ok := got.LeadHarness(""); !ok || h != "sprig" {
		t.Fatalf("LeadHarness() = %q %v, want sprig", h, ok)
	}
	if h, ok := got.LeadHarness("agy"); !ok || h != "agy" {
		t.Fatalf("LeadHarness(agy) = %q %v, want agy", h, ok)
	}

	// Priority fallback without lead_harness -> [steward] harness -> default -> FirstConfiguredHarness.
	c1 := Config{Default: "codex", Steward: Steward{Harness: "opencode"}}
	if h, ok := c1.LeadHarness(""); !ok || h != "opencode" {
		t.Fatalf("LeadHarness fallback to steward.harness = %q %v", h, ok)
	}
	c2 := Config{Default: "codex"}
	if h, ok := c2.LeadHarness(""); !ok || h != "codex" {
		t.Fatalf("LeadHarness fallback to default = %q %v", h, ok)
	}
	c3 := Config{Harness: map[string]Harness{
		"pi":     {Command: "pi"},
		"codex":  {Command: "codex"},
		"hermes": {Command: "hermes"},
	}}
	if h, ok := c3.FirstConfiguredHarness(); !ok || h != "codex" {
		t.Fatalf("FirstConfiguredHarness = %q %v, want codex", h, ok)
	}
	c4 := Config{Harness: map[string]Harness{
		"zeta":  {Command: "zeta"},
		"alpha": {Command: "alpha"},
	}}
	if h, ok := c4.FirstConfiguredHarness(); !ok || h != "alpha" {
		t.Fatalf("FirstConfiguredHarness custom = %q %v, want alpha", h, ok)
	}
	// agy is never picked for a job nobody named it for.
	agys := map[string]Harness{"agy": {Command: "agy"}, "aaa": {Command: "/opt/bin/agy"}, "codex": {Command: "agy"}}
	if h, ok := (Config{Harness: agys}).LeadHarness(""); ok || h != "" {
		t.Fatalf("only agy configured: %q %v", h, ok)
	}
	agys["zeta"] = Harness{Command: "zeta"}
	if h, ok := (Config{Harness: agys}).StewardHarness(""); !ok || h != "zeta" {
		t.Fatalf("agy and zeta: %q %v, want zeta", h, ok)
	}
	for _, c := range []Config{{Harness: agys, Default: "agy"}, {Harness: agys, Steward: Steward{Harness: "agy"}}} {
		if h, ok := c.LeadHarness(""); !ok || h != "agy" {
			t.Fatalf("a setting that names agy: %q %v", h, ok)
		}
	}
	if h, ok := (Config{}).FirstConfiguredHarness(); ok || h != "" {
		t.Fatalf("empty config FirstConfiguredHarness = %q %v", h, ok)
	}
}
