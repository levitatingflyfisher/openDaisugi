package config

import (
	"os"
	"strings"
	"testing"
)

func TestAVentureEntryNamesTheFolder(t *testing.T) {
	c := Config{Floor: Floor{Ventures: map[string]string{"lead-acme": "Acme"}}}
	name, dir := c.Venture("/work/lead-acme")
	if name != "Acme" || dir != "/work/lead-acme" {
		t.Fatalf("got %q %q", name, dir)
	}
}

func TestAFolderBelowAVentureBelongsToIt(t *testing.T) {
	c := Config{Floor: Floor{Ventures: map[string]string{"lead-acme": "Acme"}}}
	name, dir := c.Venture("/work/lead-acme/src/api/")
	if name != "Acme" || dir != "/work/lead-acme" {
		t.Fatalf("got %q %q", name, dir)
	}
}

func TestALeadFolderWithNoEntryDropsTheLeadPrefix(t *testing.T) {
	name, dir := Config{}.Venture("/work/lead-zeta")
	if name != "zeta" || dir != "/work/lead-zeta" {
		t.Fatalf("got %q %q", name, dir)
	}
	name, dir = Config{}.Venture("/work/lead-zeta/docs")
	if name != "zeta" || dir != "/work/lead-zeta" {
		t.Fatalf("below a lead folder: got %q %q", name, dir)
	}
}

func TestAnyOtherFolderIsNamedByItsBaseName(t *testing.T) {
	name, dir := Config{}.Venture("/work/beta")
	if name != "beta" || dir != "/work/beta" {
		t.Fatalf("got %q %q", name, dir)
	}
	if name, dir := (Config{}).Venture(""); name != "" || dir != "" {
		t.Fatalf("an empty cwd: got %q %q", name, dir)
	}
	// "lead-" alone is not a lead folder: nothing would be left to show.
	if name, _ := (Config{}).Venture("/work/lead-"); name != "lead-" {
		t.Fatalf("a bare prefix: got %q", name)
	}
}

func TestAnEntryWinsOverANearerLeadFolder(t *testing.T) {
	c := Config{Floor: Floor{Ventures: map[string]string{"acme": "Acme"}}}
	name, dir := c.Venture("/work/acme/lead-x")
	if name != "Acme" || dir != "/work/acme" {
		t.Fatalf("got %q %q", name, dir)
	}
}

func TestTheVenturesTableRoundTripsAndStaysOutWhenEmpty(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := Save(Config{Default: "claude"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(Path())
	if strings.Contains(string(b), "floor") {
		t.Fatalf("an empty floor table was written: %s", b)
	}
	if err := os.WriteFile(Path(), []byte("default = \"claude\"\n\n[floor.ventures]\n\"lead-acme\" = \"Acme\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Floor.Ventures["lead-acme"] != "Acme" {
		t.Fatalf("ventures = %v", got.Floor.Ventures)
	}
	if err := Save(got); err != nil {
		t.Fatal(err)
	}
	again, _, err := Load()
	if err != nil || again.Floor.Ventures["lead-acme"] != "Acme" {
		t.Fatalf("after a save: %v %v", again.Floor.Ventures, err)
	}
}
