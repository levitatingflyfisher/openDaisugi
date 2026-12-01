package testhome

import (
	"os"
	"testing"
)

// A test run from inside a coppice pane carries the pane's identity and
// the operator's server socket. Isolate drops both: a test client must
// never speak as the operator's pane, nor dial the operator's server.
func TestIsolateDropsTheCallersPaneAndSocket(t *testing.T) {
	t.Setenv(parentVar, "")
	t.Setenv("COPPICE_PANE", "w1:p1")
	t.Setenv("COPPICE_SOCK", "/run/user/1000/coppice.sock")
	t.Setenv("COPPICE_DATA_DIR", "/somewhere")
	dir, err := Isolate("testhome-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, k := range []string{"COPPICE_PANE", "COPPICE_SOCK", "COPPICE_DATA_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s is still set after Isolate: %q", k, v)
		}
	}
}

// A child the test starts carries the test's own fake pane and server
// socket; a child's Isolate keeps them.
func TestAChildKeepsTheTestsOwnPaneAndSocket(t *testing.T) {
	t.Setenv(parentVar, t.TempDir())
	t.Setenv("COPPICE_PANE", "w9:p9")
	t.Setenv("COPPICE_SOCK", "/tmp/test-server.sock")
	if _, err := Isolate("testhome-child-*"); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("COPPICE_PANE") != "w9:p9" || os.Getenv("COPPICE_SOCK") != "/tmp/test-server.sock" {
		t.Fatalf("a child lost its test's pane or socket: %q %q", os.Getenv("COPPICE_PANE"), os.Getenv("COPPICE_SOCK"))
	}
}
