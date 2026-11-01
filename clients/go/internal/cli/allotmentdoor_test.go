package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daisugi-verify/allotment"
)

// doorStatus is a ledger where one lease runs gemma on the graphics card.
func doorStatus(cmd string, _ int) any {
	switch cmd {
	case "allotment.status":
		return allotment.StatusReply{Status: allotment.Status{Cards: []allotment.CardStatus{
			{GPU: "ram", Leases: []allotment.LeaseStatus{{Lease: allotment.Lease{Model: "phi4", State: allotment.Held, Band: allotment.Lead}}}},
			{GPU: "0", Leases: []allotment.LeaseStatus{{Lease: allotment.Lease{Model: "gemma", State: allotment.Held, Band: allotment.Lead}}}},
		}}}
	case "allotment.claim":
		return allotment.ClaimReply{Granted: true, Lease: &allotLease}
	}
	return allotment.ReleaseReply{}
}

func doorEnv(t *testing.T, sock string) *Env {
	t.Helper()
	var out, errb strings.Builder
	if sock == "" {
		sock = t.TempDir() + "/none.sock"
	}
	return &Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		env: map[string]string{"HOME": t.TempDir(), "PATH": "/usr/bin:/bin", "COPPICE_SOCK": sock}}
}

func TestTheDoorCommandRidesALeaseAndClaimsWithoutOne(t *testing.T) {
	a := newAllotArbiter(t, doorStatus)
	reached := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		io.WriteString(w, "{}")
	}))
	defer up.Close()
	e := doorEnv(t, a.path)
	door, listen, err := e.allotDoor(allotment.DefaultConfig(), []string{"--upstream", up.URL, "--listen", "127.0.0.1:0", "--band", "scavenger", "--wait", "3"})
	if err != nil {
		t.Fatal(err)
	}
	if listen != "127.0.0.1:0" {
		t.Fatalf("listen is %q", listen)
	}
	srv := httptest.NewServer(door)
	defer srv.Close()
	post := func(model string) int {
		resp, err := http.Post(srv.URL+"/api/chat", "application/json",
			strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"x"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Logf("the door said: %s", b)
		}
		return resp.StatusCode
	}
	// gemma has a live lease on the graphics card: the call rides it.
	if code := post("gemma:latest"); code != 200 || a.count("allotment.claim") != 0 {
		t.Fatalf("exit %d, %d claims for a model that a lease runs", code, a.count("allotment.claim"))
	}
	// phi4 has a lease on memory only, which is no lease on the card.
	if code := post("phi4"); code != 200 || a.count("allotment.claim") != 1 {
		t.Fatalf("exit %d, %d claims for a model no lease runs", code, a.count("allotment.claim"))
	}
	got := a.last("allotment.claim")
	if got["holder"] != "door/phi4" || got["model"] != "phi4" || got["band"] != "scavenger" {
		t.Fatalf("the door's claim was %v", got)
	}
	if reached != 2 {
		t.Fatalf("the model server got %d calls", reached)
	}
}

func TestTheDoorCommandRefusesAModelServerOnTheCallersPort(t *testing.T) {
	e := doorEnv(t, "")
	// The endpoint of the config is the port the callers know. A door
	// that sends its calls there would call itself.
	_, _, err := e.allotDoor(allotment.DefaultConfig(), []string{"--upstream", "http://localhost:11435"})
	if err == nil || !strings.Contains(err.Error(), "must listen somewhere else") {
		t.Fatalf("the error was %v", err)
	}
	for _, args := range [][]string{{}, {"--upstream"}, {"--upstream", "nonsense"}, {"--upstream", "http://127.0.0.1:1", "--band", "royal"},
		{"--upstream", "http://127.0.0.1:1", "--wait", "-4"}, {"--upstream", "http://127.0.0.1:1", "--frob", "x"}} {
		if _, _, err := e.allotDoor(allotment.DefaultConfig(), args); err == nil {
			t.Errorf("no error for %q", args)
		}
	}
	off := allotment.DefaultConfig()
	off.Mode = allotment.ModeOff
	if _, _, err := e.allotDoor(off, []string{"--upstream", "http://127.0.0.1:1"}); err == nil || !strings.Contains(err.Error(), "off") {
		t.Fatalf("with the allotment off the error was %v", err)
	}
}

func TestDoorListenerTakesTheSocketSystemdHandsOver(t *testing.T) {
	if _, ok := systemdSocket(map[string]string{"LISTEN_FDS": "1", "LISTEN_PID": "1"}, 4242); ok {
		t.Fatal("a socket meant for another process was taken")
	}
	if _, ok := systemdSocket(map[string]string{}, 4242); ok {
		t.Fatal("a socket was found with nothing handed over")
	}
	if fd, ok := systemdSocket(map[string]string{"LISTEN_FDS": "1", "LISTEN_PID": "4242"}, 4242); !ok || fd != 3 {
		t.Fatalf("fd %d, %v", fd, ok)
	}
	if _, ok := systemdSocket(map[string]string{"LISTEN_FDS": "2", "LISTEN_PID": "4242"}, 4242); ok {
		t.Fatal("two sockets were taken as one")
	}
}

// The door records each call in the data home's calls folder.
func TestTheDoorCommandRecordsInTheDataHome(t *testing.T) {
	a := newAllotArbiter(t, doorStatus)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"message":{"content":"hi"},"done":true,"done_reason":"stop"}`)
	}))
	defer up.Close()
	e := doorEnv(t, a.path)
	home := t.TempDir()
	e.env["OPENDAISUGI_HOME"] = home
	door, _, err := e.allotDoor(allotment.DefaultConfig(), []string{"--upstream", up.URL, "--listen", "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(door)
	resp, err := http.Post(srv.URL+"/api/chat", "application/json", strings.NewReader(`{"model":"gemma","messages":[{"role":"user","content":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	srv.Close()
	door.Recorder.Close()
	b, err := os.ReadFile(allotment.CallsFile(filepath.Join(home, "calls"), time.Now()))
	if err != nil || !strings.Contains(string(b), `"output":"hi"`) || !strings.Contains(string(b), `"door":"local"`) {
		t.Fatalf("the record is %q, %v", b, err)
	}
}

// A record door takes its upstream and its address from the config, and
// claims nothing.
func TestTheRecordDoorCommandReadsItsConfig(t *testing.T) {
	e := doorEnv(t, "")
	e.env["OPENDAISUGI_HOME"] = t.TempDir()
	cfg := allotment.DefaultConfig()
	cfg.RecordDoors = map[string]allotment.RecordDoorConfig{"bifrost": {Upstream: "https://bifrost.example", Listen: "127.0.0.1:11440"}}
	door, listen, err := e.allotDoor(cfg, []string{"--record", "bifrost"})
	if err != nil {
		t.Fatal(err)
	}
	defer door.Recorder.Close()
	if door.Name != "bifrost" || door.Ledger != nil || listen != "127.0.0.1:11440" || door.Recorder == nil {
		t.Fatalf("door %s, ledger %v, listen %q", door.Name, door.Ledger, listen)
	}
	// A record door needs no ledger, so the allotment may be off.
	cfg.Mode = allotment.ModeOff
	if d, _, err := e.allotDoor(cfg, []string{"--record", "bifrost"}); err != nil {
		t.Fatalf("with the allotment off: %v", err)
	} else {
		d.Recorder.Close()
	}
	for _, args := range [][]string{{"--record", "nobody"}, {"--record", "bifrost", "--upstream", "http://127.0.0.1:1"},
		{"--record", "bifrost", "--band", "lead"}} {
		if _, _, err := e.allotDoor(cfg, args); err == nil {
			t.Errorf("no error for %q", args)
		}
	}
}

// With no data home the door records nothing rather than write the
// record into whatever folder it was started in.
func TestTheDoorWithNoDataHomeRecordsNothing(t *testing.T) {
	e := doorEnv(t, "")
	cwd, _ := os.Getwd()
	if !strings.HasPrefix(e.dataHome(), "/") {
		if r := e.callRecorder(); r != nil {
			r.Close()
			t.Fatalf("a recorder for the relative data home %q", e.dataHome())
		}
	} else {
		t.Skipf("this env has the data home %s", e.dataHome())
	}
	if _, err := os.Stat(filepath.Join(cwd, ".opendaisugi")); err == nil {
		t.Fatal("a data folder was made in the working folder")
	}
	var nilRec *allotment.Recorder
	nilRec.Close()
}
