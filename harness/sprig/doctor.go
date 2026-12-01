package sprig

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"daisugi-verify/pando"
)

// DoctorCheck is one host diagnostic item reported by `sprig doctor`.
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

func runDoctor(args []string, stdout, stderr io.Writer, probe RouteProbe) int {
	fs := flag.NewFlagSet("sprig doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	checks := collectDoctorChecks(probe)
	if *jsonOut {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"checks": checks})
	} else {
		fmt.Fprintln(stdout, "sprig doctor")
		fmt.Fprintln(stdout)
		for _, chk := range checks {
			tag := "[OK]  "
			switch chk.Status {
			case "warn":
				tag = "[WARN]"
			case "fail":
				tag = "[FAIL]"
			}
			fmt.Fprintf(stdout, "%s %-16s %s\n", tag, chk.Name, chk.Detail)
			if chk.Fix != "" {
				fmt.Fprintf(stdout, "       fix: %s\n", chk.Fix)
			}
		}
	}

	anyBackend := false
	hasFail := false
	for _, chk := range checks {
		if (chk.Name == "backend:agy" || chk.Name == "backend:claude" || chk.Name == "backend:opencode" || chk.Name == "backend:local") && chk.Status == "ok" {
			anyBackend = true
		}
		if chk.Status == "fail" {
			hasFail = true
		}
	}
	if !anyBackend || hasFail {
		return 1
	}
	return 0
}

func collectDoctorChecks(probe RouteProbe) []DoctorCheck {
	var checks []DoctorCheck

	// 1. CLI backends (agy, claude, opencode)
	for _, b := range []struct {
		name, bin, fix string
	}{
		{"backend:agy", "agy", BackendFixHint("agy")},
		{"backend:claude", "claude", BackendFixHint("claude")},
		{"backend:opencode", "opencode", BackendFixHint("opencode")},
	} {
		if b.bin == "agy" && agyHeld {
			checks = append(checks, DoctorCheck{Name: b.name, Status: "warn", Detail: "switched off", Fix: b.fix})
		} else if path, err := probe.lookPath(b.bin); err == nil {
			checks = append(checks, DoctorCheck{Name: b.name, Status: "ok", Detail: path})
		} else {
			checks = append(checks, DoctorCheck{Name: b.name, Status: "warn", Detail: "not found on PATH", Fix: b.fix})
		}
	}

	// 2. Local OpenAI/Ollama endpoint
	localURL := resolveLocalBaseURL("", probe)
	if localURL == "" {
		localURL = DefaultLocalBaseURL
	}
	if hostPort, ok := endpointHostPort(localURL); ok && tcpReachable(hostPort, 150*time.Millisecond) {
		checks = append(checks, DoctorCheck{Name: "backend:local", Status: "ok", Detail: localURL + " reachable"})
	} else {
		checks = append(checks, DoctorCheck{
			Name:   "backend:local",
			Status: "warn",
			Detail: localURL + " unreachable",
			Fix:    BackendFixHint("local"),
		})
	}

	// 3. Daisugi warden
	if path, err := probe.lookPath("daisugi"); err == nil {
		checks = append(checks, DoctorCheck{Name: "warden", Status: "ok", Detail: path + " (warden check available)"})
	} else {
		checks = append(checks, DoctorCheck{
			Name:   "warden",
			Status: "fail",
			Detail: "daisugi binary not found on PATH (tool calls fail closed)",
			Fix:    "Install daisugi: scripts/install.sh (or pass --warden=off to bypass during testing)",
		})
	}

	// 4. Default XDG session store
	sessDir := DefaultSessionDir()
	if fi, err := os.Stat(sessDir); err == nil && fi.IsDir() {
		checks = append(checks, DoctorCheck{Name: "sessions", Status: "ok", Detail: sessDir})
	} else {
		checks = append(checks, DoctorCheck{
			Name:   "sessions",
			Status: "ok",
			Detail: sessDir + " (will be created with mode 0700 on first run)",
		})
	}

	// 5. Pando memory store
	storeEnv := strings.TrimSpace(probe.getenv(pando.StoreVar))
	if storeEnv != "" && !strings.EqualFold(storeEnv, "none") {
		checks = append(checks, DoctorCheck{Name: "pando", Status: "ok", Detail: "store=" + storeEnv + " (from $" + pando.StoreVar + ")"})
	} else {
		home, _ := os.UserHomeDir()
		pandoDir := filepath.Join(sprigDataHome(probe.getenv, home), "pando")
		if fi, err := os.Stat(pandoDir); err == nil && fi.IsDir() {
			checks = append(checks, DoctorCheck{Name: "pando", Status: "ok", Detail: pandoDir + " (pass --pando=read|write to enable)"})
		} else {
			checks = append(checks, DoctorCheck{
				Name:   "pando",
				Status: "warn",
				Detail: "no Pando store configured (optional)",
				Fix:    "Set " + pando.StoreVar + "=<store> or pass --pando=<store>:write",
			})
		}
	}

	// 6. Willow rooms directory
	roomsDir := DefaultRoomsDir()
	if rooms, err := ListLocalRooms(roomsDir); err == nil && len(rooms) > 0 {
		checks = append(checks, DoctorCheck{Name: "rooms", Status: "ok", Detail: fmt.Sprintf("%s (%d room(s))", roomsDir, len(rooms))})
	} else {
		checks = append(checks, DoctorCheck{
			Name:   "rooms",
			Status: "ok",
			Detail: roomsDir + " (0 rooms; create with 'sprig room <name> \"hello\"')",
		})
	}

	// 7. Coppice server socket
	sock := defaultCoppiceSocket(probe.getenv)
	if sock != "" && unixSocketReachable(sock, 150*time.Millisecond) {
		checks = append(checks, DoctorCheck{Name: "coppice-server", Status: "ok", Detail: sock + " connected"})
	} else {
		checks = append(checks, DoctorCheck{
			Name:   "coppice-server",
			Status: "warn",
			Detail: "not running (sprig works standalone using local XDG sessions)",
			Fix:    "Run 'coppice server start' to share live conversations with coppice TUI and web",
		})
	}

	return checks
}

func endpointHostPort(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	if _, _, err := net.SplitHostPort(u.Host); err == nil {
		return u.Host, true
	}
	if u.Scheme == "https" {
		return net.JoinHostPort(u.Host, "443"), true
	}
	return net.JoinHostPort(u.Host, "80"), true
}

func tcpReachable(addr string, timeout time.Duration) bool {
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func unixSocketReachable(path string, timeout time.Duration) bool {
	c, err := net.DialTimeout("unix", path, timeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func defaultCoppiceSocket(getenv func(string) string) string {
	if s := strings.TrimSpace(getenv("COPPICE_SOCKET")); s != "" {
		return s
	}
	if rt := strings.TrimSpace(getenv("XDG_RUNTIME_DIR")); rt != "" {
		return filepath.Join(rt, "coppice", "server.sock")
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "state", "coppice", "server.sock")
}
