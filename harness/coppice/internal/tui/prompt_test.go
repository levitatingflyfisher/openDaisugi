package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func TestParseSlashCommandOnlyMatchesLeadingSlash(t *testing.T) {
	if cmd, args, ok := ParseSlashCommand("/split"); !ok || cmd != "split" || len(args) != 0 {
		t.Fatalf("/split -> %q %v %v", cmd, args, ok)
	}
	if cmd, args, ok := ParseSlashCommand("  /rename my api  "); !ok || cmd != "rename" || strings.Join(args, " ") != "my api" {
		t.Fatalf("/rename -> %q %v %v", cmd, args, ok)
	}
	// Bare words are ALWAYS conversation text, never ambiguously parsed as plumbing.
	for _, line := range []string{"claude", "list", "close docs", "open claude", "swap 1 2", "tree", ""} {
		if _, _, ok := ParseSlashCommand(line); ok {
			t.Fatalf("bare word %q must NOT be parsed as a slash command", line)
		}
	}
}

func promptFloor(t *testing.T) *floor {
	t.Helper()
	m := &Model{Rows: []Row{
		{ID: "a", State: "working", Age: 1},
		{ID: "b", State: "working", Age: 2},
		{ID: "c", State: "working", Age: 3},
	}, Tiles: tiles.New(tiles.One, 1), Screens: map[string]*attach.Screen{}}
	m.SelectConversation("a")
	f := testFloor(m, 200)
	f.o.DataDir = t.TempDir()
	return f
}

func TestDefaultFloorStateIsOneUnlocked(t *testing.T) {
	dir := t.TempDir()
	if layout, locked := readFloorState(dir); layout != tiles.One || locked {
		t.Fatalf("missing file gave %q %v, want tiles.One unlocked", layout, locked)
	}
	if err := os.WriteFile(filepath.Join(dir, "floor.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if layout, locked := readFloorState(dir); layout != tiles.One || locked {
		t.Fatalf("garbage gave %q %v, want tiles.One unlocked", layout, locked)
	}
	if err := os.WriteFile(filepath.Join(dir, "floor.json"), []byte(`{"layout":"grid","locked":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if layout, locked := readFloorState(dir); layout != tiles.One || !locked {
		t.Fatalf("unknown layout gave %q %v, want tiles.One locked", layout, locked)
	}
	if layout, locked := readFloorState(""); layout != tiles.One || locked {
		t.Fatalf("no data dir gave %q %v", layout, locked)
	}
}

func TestOptInSplitToggleAndFloorJSONPersistence(t *testing.T) {
	f := promptFloor(t)
	if f.m.Tiles.Layout != tiles.One {
		t.Fatalf("default layout = %q, want one", f.m.Tiles.Layout)
	}
	if err := f.runSlashCommand("split", nil); err != nil {
		t.Fatal(err)
	}
	if f.m.Tiles.Layout != tiles.Focus {
		t.Fatalf("after /split layout = %q, want focus", f.m.Tiles.Layout)
	}
	if layout, locked := readFloorState(f.o.DataDir); layout != tiles.Focus || locked {
		t.Fatalf("readFloorState = %q %v", layout, locked)
	}
	if err := f.runSlashCommand("split", nil); err != nil {
		t.Fatal(err)
	}
	if f.m.Tiles.Layout != tiles.One {
		t.Fatalf("second /split layout = %q, want one", f.m.Tiles.Layout)
	}
	entries, err := os.ReadDir(f.o.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != floorFile {
		t.Fatalf("stray files in data dir: %v", entries)
	}
}

func TestLayoutWithUnknownWordTeaches(t *testing.T) {
	for _, args := range [][]string{nil, {"grid"}} {
		f := promptFloor(t)
		if err := f.setLayout(args); err != nil {
			t.Fatal(err)
		}
		if f.m.Message != layoutNeedsMessage {
			t.Fatalf("%v gave message %q", args, f.m.Message)
		}
	}
}
