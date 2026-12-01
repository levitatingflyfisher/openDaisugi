package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadText(t *testing.T, text string) (Config, error) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	os.MkdirAll(filepath.Dir(Path()), 0o700)
	os.WriteFile(Path(), []byte(text), 0o600)
	c, _, err := Load()
	return c, err
}

func TestWithNoMemoryTablePanesStartBareAndTheCapsAreTheDefaults(t *testing.T) {
	c, err := loadText(t, "default = \"claude\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Memory.PaneScopeOn() {
		t.Error("pane scopes are on with no memory table")
	}
	if got := c.Memory.PaneCaps(); got != (MemoryCaps{High: "4G", Max: "6G", SwapMax: "2G"}) {
		t.Errorf("default caps = %+v", got)
	}
	if c.Memory.SliceName() != "app-coppice.slice" {
		t.Errorf("slice = %q", c.Memory.SliceName())
	}
}

func TestTheMemoryTableIsRead(t *testing.T) {
	c, err := loadText(t, "[memory]\npane_scope = \"on\"\nslice = \"\"\npane_max = \"8G\"\n\n[memory.label.Cedar]\nmax = \"12G\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Memory.PaneScopeOn() || c.Memory.SliceName() != "" {
		t.Errorf("scope on = %v, slice = %q", c.Memory.PaneScopeOn(), c.Memory.SliceName())
	}
	if got := c.Memory.PaneCaps(); got != (MemoryCaps{High: "4G", Max: "8G", SwapMax: "2G"}) {
		t.Errorf("caps = %+v", got)
	}
	if c.Memory.Label["Cedar"].Max != "12G" {
		t.Errorf("label caps = %+v", c.Memory.Label)
	}
}

// Each value is put on a systemd-run command line, so a value that is not
// what its key takes is a config error, never passed on.
func TestABadMemoryValueIsAConfigError(t *testing.T) {
	for text, want := range map[string]string{
		"[memory]\npane_scope = \"auto\"\n":          "memory.pane_scope",
		"[memory]\npane_max = \"6G -p Foo=1\"\n":     "memory.pane_max",
		"[memory]\npane_high = \"half\"\n":           "memory.pane_high",
		"[memory]\nslice = \"x.slice --user\"\n":     "memory.slice",
		"[memory.label.Alder]\nswap_max = \"2 G\"\n": "memory.label.Alder.swap_max",
	} {
		_, err := loadText(t, text)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want one naming %s", text, err, want)
		}
	}
}

func TestTheRecoverTableIsReadAndIsOffByDefault(t *testing.T) {
	c, err := loadText(t, "default = \"claude\"\n")
	if err != nil || c.Recover.Auto || c.Recover.MemFloor() != 8000 {
		t.Fatalf("no table: auto = %v, floor = %d, err = %v", c.Recover.Auto, c.Recover.MemFloor(), err)
	}
	c, err = loadText(t, "[recover]\nauto = true\norder = [\"Cedar\", \"Larch\"]\nmem_floor_mb = 0\n")
	if err != nil || !c.Recover.Auto || len(c.Recover.Order) != 2 || c.Recover.MemFloor() != 0 {
		t.Fatalf("table: %+v, err = %v", c.Recover, err)
	}
	if _, err := loadText(t, "[recover]\nmem_floor_mb = -1\n"); err == nil || !strings.Contains(err.Error(), "recover.mem_floor_mb") {
		t.Fatalf("a floor below zero: err = %v", err)
	}
}

// The order of loss is one list in the config, and its
// default is the reverse of recover.order.
func TestTheShedOrderIsTheReverseOfTheRecoverOrderUnlessItIsGiven(t *testing.T) {
	c, err := loadText(t, "[recover]\norder = [\"Cedar\", \"Larch\", \"Alder\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Memory.ShedOrderOr(c.Recover.Order), " "); got != "Alder Larch Cedar" {
		t.Errorf("default shed order = %q", got)
	}
	c, err = loadText(t, "[memory]\nshed_order = [\"Ash\", \"Yew\"]\n[recover]\norder = [\"Cedar\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Memory.ShedOrderOr(c.Recover.Order), " "); got != "Ash Yew" {
		t.Errorf("given shed order = %q", got)
	}
}

func TestThePressureLevelsAndTheScopeWeightsHaveDefaultsAndAreChecked(t *testing.T) {
	c, err := loadText(t, "default = \"claude\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if w, s := c.Memory.Pressures(); w != 15 || s != 25 || c.Memory.CPUWeight() != 100 || c.Memory.OomdPref() != "avoid" {
		t.Errorf("defaults: warn %d shed %d weight %d oomd %q", w, s, c.Memory.CPUWeight(), c.Memory.OomdPref())
	}
	for text, want := range map[string]string{
		"[memory]\nwarn_pressure = 30\nshed_pressure = 20\n": "memory.warn_pressure",
		"[memory]\nshed_pressure = 120\n":                    "memory.shed_pressure",
		"[memory]\npane_cpu_weight = 0\n":                    "memory.pane_cpu_weight",
		"[memory]\npane_oomd = \"never\"\n":                  "memory.pane_oomd",
	} {
		if _, err := loadText(t, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want one naming %s", text, err, want)
		}
	}
}
