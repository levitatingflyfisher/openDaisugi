package fence

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The coppice socket grant reaches the socket file and nothing else in its
// folder, run for real: with Landlock alone and in the sandbox. The folder
// holds a second socket and a plan.json, as a coppice pane's does.
func TestBoxTheSocketGrantIsTheFileAlone(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	// A short folder: a socket path has a 108-byte limit.
	base, err := os.MkdirTemp("", "ps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	dir := filepath.Join(base, "p", "0123456789ab")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent.sock", "other.sock"} {
		l, err := net.Listen("unix", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("hi\n"))
				_ = c.Close()
			}
		}()
	}
	writeFile(t, filepath.Join(dir, "plan.json"), "{}")
	script := `D="` + dir + `"
for s in agent other; do
  /usr/bin/python3 -c 'import socket,sys
c=socket.socket(socket.AF_UNIX); c.connect(sys.argv[1]); print(sys.argv[2]+"-OK", c.recv(3).decode().strip())' "$D/$s.sock" "$s" 2>/dev/null
done
cat "$D/plan.json" >/dev/null 2>&1 && echo PLAN-READ
echo x > "$D/plan.json" 2>/dev/null && echo PLAN-WRITTEN
ls "$D" 2>/dev/null | grep . && echo LISTED
echo done`
	for _, sandbox := range []bool{false, true} {
		out := runFenced(t, d, h, sandbox, []string{"--coppice-socket", filepath.Join(dir, "agent.sock")}, script)
		if !strings.Contains(out, "agent-OK hi") || !strings.Contains(out, "done") {
			t.Errorf("sandbox=%v: the granted socket did not answer:\n%s", sandbox, out)
		}
		bads := []string{"PLAN-READ", "PLAN-WRITTEN", "LISTED"}
		// Landlock alone blocks unix-socket connects only from ABI 9; in the
		// sandbox bwrap mounts only agent.sock so other.sock is absent at any ABI.
		if sandbox || !h.weakIPC {
			bads = append([]string{"other-OK"}, bads...)
		}
		for _, bad := range bads {
			if strings.Contains(out, bad) {
				t.Errorf("sandbox=%v: %s\n%s", sandbox, bad, out)
			}
		}
	}
}
