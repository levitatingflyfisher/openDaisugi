package sprig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSprigPersonaLoadsSoulAndFreeHandProfile(t *testing.T) {
	home := t.TempDir()
	pdir := filepath.Join(home, ".opendaisugi", "personas", "lab-bench")
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	soulMD := "# Lab Bench (Experimentalist)\n\nCheck units and close the energy balance first.\n"
	soulJSON := `{"id":"lab-bench","name":"Lab Bench","role":"Experimentalist","sprig_profile":"freehand","pando_store":"research"}`
	if err := os.WriteFile(filepath.Join(pdir, "SOUL.md"), []byte(soulMD), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "soul.json"), []byte(soulJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("OPENDAISUGI_HOME", filepath.Join(home, ".opendaisugi"))
	t.Setenv("OPENDAISUGI_PERSONAS_DIR", "")

	var gotOpts ModelOptions
	cli := &CLI{
		Version: "test",
		NewModel: func(opts ModelOptions) (Model, error) {
			gotOpts = opts
			return modelFunc(func(history []Message) (Message, error) {
				return Message{Role: "assistant", Text: "42 J verified."}, nil
			}), nil
		},
	}
	var out, errBuf bytes.Buffer
	code := cli.Run([]string{"--persona", "lab-bench", "--warden=off", "--session-dir", "none", "verify units"}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("sprig --persona exit=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	if !gotOpts.SystemSet || !strings.Contains(gotOpts.System, "Check units and close the energy balance first.") {
		t.Fatalf("expected SOUL.md in system prompt, got SystemSet=%v System=%q", gotOpts.SystemSet, gotOpts.System)
	}
	if !strings.Contains(gotOpts.System, "FreeHand mode") {
		t.Fatalf("expected FreeHand prompt combined from soul.json sprig_profile=freehand, got %q", gotOpts.System)
	}
	if len(gotOpts.Tools) != 1 || gotOpts.Tools[0] != "bash" {
		t.Fatalf("expected single bash tool from freehand profile, got %v", gotOpts.Tools)
	}
	if !strings.Contains(out.String(), "42 J verified.") {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
}

func TestSprigPersonaMissingFailsClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OPENDAISUGI_HOME", filepath.Join(home, ".opendaisugi"))
	t.Setenv("OPENDAISUGI_PERSONAS_DIR", "")

	cli := &CLI{Version: "test"}
	var out, errBuf bytes.Buffer
	code := cli.Run([]string{"--persona", "nonexistent", "--warden=off", "hello"}, nil, &out, &errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "not found") {
		t.Fatalf("expected exit 2 + not found, got code=%d err=%q", code, errBuf.String())
	}
}

func personaHome(t *testing.T, envelope string) (string, string) {
	t.Helper()
	home := t.TempDir()
	pdir := filepath.Join(home, ".opendaisugi", "personas", "clerk")
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "SOUL.md"), []byte("# Clerk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if envelope != "" {
		if err := os.WriteFile(filepath.Join(pdir, "warden-envelope.json"), []byte(envelope), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("OPENDAISUGI_HOME", filepath.Join(home, ".opendaisugi"))
	t.Setenv("OPENDAISUGI_PERSONAS_DIR", "")
	return home, pdir
}

// A persona's warden-envelope.json is the run's second envelope: found when
// the folder has one, none when it has not, and refused when it is not an
// envelope or not a regular file.
func TestSprigPersonaEnvelopeIsFoundOrRefused(t *testing.T) {
	_, pdir := personaHome(t, `{"generated_by":"t","task":"t","permissions":{"file_read":["/w/**"]}}`)
	p, err := loadPersonaConfig("clerk", os.Getenv)
	if err != nil || p.EnvelopePath != filepath.Join(pdir, "warden-envelope.json") {
		t.Fatalf("envelope not found: %+v %v", p, err)
	}

	personaHome(t, "")
	if p, err := loadPersonaConfig("clerk", os.Getenv); err != nil || p.EnvelopePath != "" {
		t.Fatalf("a folder with no envelope: %+v %v", p, err)
	}

	for _, bad := range []string{`{"mode":"enforce","allow_outbound_without_approval":false}`, "not json", "[]"} {
		personaHome(t, bad)
		if _, err := loadPersonaConfig("clerk", os.Getenv); err == nil || !strings.Contains(err.Error(), "not an envelope") {
			t.Fatalf("%q: err %v, want a not-an-envelope refusal", bad, err)
		}
	}

	_, pdir = personaHome(t, "")
	if err := os.Symlink("/etc/hostname", filepath.Join(pdir, "warden-envelope.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPersonaConfig("clerk", os.Getenv); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("a symlinked envelope: err %v", err)
	}
}

// With an envelope, the warden is the only thing that keeps it: --warden=off
// is refused, and every check carries --narrow <the file>.
func TestSprigPersonaEnvelopeNeedsTheWardenAndNarrowsEachCheck(t *testing.T) {
	_, pdir := personaHome(t, `{"generated_by":"t","task":"t","permissions":{"file_read":["/w/**"]}}`)
	cli := &CLI{Version: "test"}
	var out, errBuf bytes.Buffer
	code := cli.Run([]string{"--persona", "clerk", "--warden=off", "--session-dir", "none", "hi"}, nil, &out, &errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "a warden envelope this run must keep") {
		t.Fatalf("--warden=off with a persona envelope: code=%d err=%q", code, errBuf.String())
	}

	argsOut := filepath.Join(t.TempDir(), "args")
	g := DaisugiWarden{Command: []string{stub(t, `printf '%s\n' "$@" > `+argsOut)}, Timeout: 2 * time.Second,
		Narrow: filepath.Join(pdir, "warden-envelope.json")}
	g.Check(ToolCall{Name: "bash", Input: map[string]any{"cmd": "ls"}})
	b, _ := os.ReadFile(argsOut)
	if !strings.Contains(string(b), "--narrow\n"+filepath.Join(pdir, "warden-envelope.json")+"\n") {
		t.Fatalf("the warden was not given --narrow: %q", b)
	}
}
