package fence

import "testing"

// The coppice socket grant is the socket file only, never its folder: a
// pane's plan.json sits beside its agent.sock, and the pane must not reach
// it (the resident MCP interface, "The fence").
func TestTheCoppiceSocketGrantIsTheSocketFileOnly(t *testing.T) {
	rt := "/run/user/1000"
	d := rt + "/coppice/p/0123456789ab"
	sock := d + "/agent.sock"
	p := Plan(Input{Home: "/home/user", Workspace: "/home/user/code/w", Sockets: []string{sock},
		Env: map[string]string{"XDG_RUNTIME_DIR": rt}})
	var under []Rule
	for _, r := range p.Rules {
		if covers(r.Path, d) {
			t.Errorf("a rule covers the pane's folder: %v", r)
		}
		if covers(d, r.Path) {
			under = append(under, r)
		}
		if covers(r.Path, rt+"/opendaisugi/mcp.sock") {
			t.Errorf("a rule reaches the resident service's socket: %v", r)
		}
	}
	if len(under) != 1 || under[0] != (Rule{sock, "unix"}) {
		t.Fatalf("the rules in the pane's folder are %v, want only %s connect", under, sock)
	}
}

// A connect rule on a socket file keeps the connect right: the kernel takes
// it on a file (Landlock ABI 9), and the other file rights stay as before.
func TestAConnectRuleOnAFileKeepsTheConnectRight(t *testing.T) {
	h := handled(IPCABI)
	if got := rights("unix", false, h); got != accResolveUnx {
		t.Errorf("unix on a file: %#x, want %#x", got, uint64(accResolveUnx))
	}
	if got := rights("ro", false, h); got&accResolveUnx != 0 {
		t.Errorf("ro on a file connects: %#x", got)
	}
	if got := rights("unix", false, handled(8)); got != 0 {
		t.Errorf("unix on a file before ABI 9: %#x, want 0", got)
	}
}
