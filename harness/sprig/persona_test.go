package sprig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
