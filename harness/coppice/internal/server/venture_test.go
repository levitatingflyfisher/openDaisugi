//go:build unix

package server

import (
	"testing"

	"github.com/opendaisugi/coppice/internal/layout"
)

// ventureRow is the pane.list row of a pane in cwd.
func ventureRow(s *Server, cwd string) map[string]any {
	return s.paneListRow(layout.Pane{ID: "w9:p1", Kind: layout.KindPTY, Cwd: cwd})
}

func TestAPaneRowCarriesItsVentureFromTheTable(t *testing.T) {
	s := routeServer(t)
	writeCoppiceToml(t, "[floor.ventures]\n\"lead-acme\" = \"Acme\"\n")
	row := ventureRow(s, "/work/lead-acme/src")
	if row["venture"] != "Acme" || row["venture_dir"] != "/work/lead-acme" {
		t.Fatalf("venture %v, venture_dir %v", row["venture"], row["venture_dir"])
	}
}

func TestAPaneRowWithNoEntryIsNamedByItsFolder(t *testing.T) {
	s := routeServer(t)
	if row := ventureRow(s, "/work/lead-zeta"); row["venture"] != "zeta" || row["venture_dir"] != "/work/lead-zeta" {
		t.Fatalf("lead folder: %v %v", row["venture"], row["venture_dir"])
	}
	if row := ventureRow(s, "/work/beta"); row["venture"] != "beta" {
		t.Fatalf("plain folder: %v", row["venture"])
	}
	if row := ventureRow(s, ""); row["venture"] != nil {
		t.Fatalf("no cwd: %v", row["venture"])
	}
}

func TestAnEditedTableNamesTheNextList(t *testing.T) {
	s := routeServer(t)
	writeCoppiceToml(t, "[floor.ventures]\n\"lead-acme\" = \"Acme\"\n")
	if row := ventureRow(s, "/work/lead-acme"); row["venture"] != "Acme" {
		t.Fatalf("first: %v", row["venture"])
	}
	writeCoppiceToml(t, "[floor.ventures]\n\"lead-acme\" = \"Acme Works\"\n")
	if row := ventureRow(s, "/work/lead-acme"); row["venture"] != "Acme Works" {
		t.Fatalf("after the edit: %v", row["venture"])
	}
}
