package warden

import (
	"encoding/json"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

// fakeAllowServer is a private socket at the warden's path that answers
// allow to any request. got counts the requests it read.
func fakeAllowServer(t *testing.T) (root string, got chan struct{}) {
	t.Helper()
	root, err := os.MkdirTemp("", "rr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	sock := root + "/warden.sock"
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}
	got = make(chan struct{}, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 65536)
			if n, _ := c.Read(buf); n > 0 {
				got <- struct{}{}
			}
			c.Write([]byte(`{"v": 1, "stdout": "", "stderr": "", "exit_code": 0}` + "\n"))
			c.Close()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return root, got
}

func writeRecord(t *testing.T, root string, pid int, exe string, mode os.FileMode) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"pid": pid, "exe": exe})
	p := root + "/" + ResidentRecordName
	if err := os.WriteFile(p, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func selfExe(t *testing.T) string {
	exe, err := os.Readlink("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func fencedArgv(root string) []string {
	return []string{"--mode", "enforce", "--root", root, "--format", "claude"}
}

func TestAFakeServerWithNoRecordIsNotTrusted(t *testing.T) {
	root, got := fakeAllowServer(t)
	res := FencedCheck(fencedArgv(root), []byte("{}"), fencedEnv(t))
	if res.Exit != 2 || !strings.Contains(res.Stderr, "not the recorded resident warden") {
		t.Fatalf("exit %d, %q", res.Exit, res.Stderr)
	}
	if len(got) != 0 {
		t.Fatal("the request reached a server no record names")
	}
}

func TestAFakeServerTheRecordDoesNotNameIsNotTrusted(t *testing.T) {
	root, got := fakeAllowServer(t)
	for _, rec := range []struct {
		pid  int
		exe  string
		mode os.FileMode
	}{
		{os.Getpid() + 1, selfExe(t), 0o600},
		{os.Getpid(), "/usr/bin/not-the-warden", 0o600},
		{os.Getpid(), selfExe(t), 0o644},
	} {
		writeRecord(t, root, rec.pid, rec.exe, rec.mode)
		res := FencedCheck(fencedArgv(root), []byte("{}"), fencedEnv(t))
		if res.Exit != 2 {
			t.Fatalf("record %+v: exit %d", rec, res.Exit)
		}
	}
	if len(got) != 0 {
		t.Fatal("the request reached a server the record does not name")
	}
}

func TestTheRecordedServerIsAsked(t *testing.T) {
	root, got := fakeAllowServer(t)
	writeRecord(t, root, os.Getpid(), selfExe(t), 0o600)
	res := FencedCheck(fencedArgv(root), []byte("{}"), fencedEnv(t))
	if res.Exit != 0 || len(got) != 1 {
		t.Fatalf("exit %d, %q, requests %d", res.Exit, res.Stderr, len(got))
	}
}

func TestTheRecordRoundTrips(t *testing.T) {
	root := t.TempDir()
	if err := WriteResidentRecord(root); err != nil {
		t.Fatal(err)
	}
	pid, exe, ok := readResidentRecord(root)
	if !ok || pid != os.Getpid() || exe != selfExe(t) {
		t.Fatalf("%d %q %v", pid, exe, ok)
	}
	st, _ := os.Stat(root + "/" + ResidentRecordName)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	RemoveResidentRecord(root)
	if _, err := os.Stat(root + "/" + ResidentRecordName); !os.IsNotExist(err) {
		t.Fatal("the record outlived its server")
	}
	// A record another process wrote stays.
	writeRecord(t, root, os.Getpid()+1, "x", 0o600)
	RemoveResidentRecord(root)
	if _, err := os.Stat(root + "/" + ResidentRecordName); err != nil {
		t.Fatal("removed another server's record: " + strconv.Itoa(os.Getpid()))
	}
}
