package install

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/internal/pyjson"
)

func piPandoPath(home string) string {
	return filepath.Join(home, ".pi/agent/extensions/pando-memory/index.ts")
}

// install --harness pi writes the Pando memory extension beside the
// warden's, with its one DAISUGI line naming this daisugi, as Python does.
func TestPiInstallWritesThePandoExtension(t *testing.T) {
	home := t.TempDir()
	written, err := InstallHarness("pi", home, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(PiDir(home), "index.ts"), piPandoPath(home)}
	if !reflect.DeepEqual(written, want) {
		t.Fatalf("written %v, want %v", written, want)
	}
	self, err := SelfEntry()
	if err != nil {
		t.Fatal(err)
	}
	line := `const DAISUGI = "daisugi";`
	if strings.Count(PiPando, line) != 1 {
		t.Fatalf("the embedded pando extension must hold %s once", line)
	}
	text := strings.Replace(PiPando, line, "const DAISUGI = "+pyjson.Dumps(self, true)+";", 1)
	got, err := os.ReadFile(piPandoPath(home))
	if err != nil || string(got) != text {
		t.Fatalf("pando extension text differs: %v", err)
	}
	if again, err := InstallHarness("pi", home, map[string]string{}); err != nil || len(again) != 0 {
		t.Fatalf("second install wrote %v %v", again, err)
	}
}

func TestPiPandoNeverWritesThroughASymlink(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Dir(piPandoPath(home)), 0o700)
	victim := filepath.Join(home, "victim.txt")
	os.WriteFile(victim, []byte("keep me"), 0o600)
	os.Symlink(victim, piPandoPath(home))
	if _, err := InstallHarness("pi", home, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if isSymlink(piPandoPath(home)) {
		t.Fatal("the planted link is still there")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep me" {
		t.Fatalf("wrote through the link: %q", b)
	}
}

func TestPiUninstallRemovesThePandoExtension(t *testing.T) {
	home := t.TempDir()
	if _, err := InstallHarness("pi", home, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	removed, err := UninstallHarness("pi", home, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{PiDir(home), filepath.Dir(piPandoPath(home))}
	if !reflect.DeepEqual(removed, want) {
		t.Fatalf("removed %v, want %v", removed, want)
	}
	if _, err := os.Lstat(filepath.Dir(piPandoPath(home))); err == nil {
		t.Fatal("pando-memory is still there")
	}
}

func TestPiTargetsNameBothFiles(t *testing.T) {
	home := "/h"
	got := Targets("pi", home, map[string]string{})
	want := []string{"/h/.pi/agent/extensions/daisugi-warden/index.ts", "/h/.pi/agent/extensions/pando-memory/index.ts"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := Targets("opencode", home, map[string]string{}); len(got) != 1 {
		t.Fatalf("opencode targets %v", got)
	}
}

// Security review, 14 Nov: a planted link at a parent dir would carry the extension
// somewhere else. Refused, as for OpenCode, and nothing is written
// through it; the check runs before either file is written.
func TestPiInstallRefusesASymlinkedParentDir(t *testing.T) {
	for _, link := range []string{".pi/agent/extensions/pando-memory", ".pi/agent/extensions/daisugi-warden"} {
		home := t.TempDir()
		elsewhere := filepath.Join(home, "elsewhere")
		os.MkdirAll(elsewhere, 0o700)
		os.MkdirAll(filepath.Dir(filepath.Join(home, link)), 0o700)
		if err := os.Symlink(elsewhere, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
		_, err := InstallHarness("pi", home, map[string]string{})
		if err == nil || !strings.Contains(err.Error(), filepath.Join(home, link)+" is a symlink") {
			t.Fatalf("%s: err %v", link, err)
		}
		if ents, _ := os.ReadDir(elsewhere); len(ents) != 0 {
			t.Fatalf("%s: wrote through the link: %v", link, ents)
		}
		if _, err := os.Stat(PiDir(home)); link != ".pi/agent/extensions/daisugi-warden" && err == nil {
			t.Fatalf("%s: the warden extension was written before the refusal", link)
		}
	}
}
