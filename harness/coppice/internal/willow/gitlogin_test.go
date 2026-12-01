package willow

import (
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The same cases as tests/test_room_git_login.py.
func TestTheLoginLeavesTheAddress(t *testing.T) {
	for _, c := range [][3]string{
		{"https://u:p%2F%40+%25@h.example:8/o/r.git", "https://h.example:8/o/r.git", "WILLOW_GIT_USER=u|WILLOW_GIT_PASSWORD=p/@+%"},
		{"HTTPS://u:a:b%zz@[fd7a::1]/r", "HTTPS://[fd7a::1]/r", "WILLOW_GIT_USER=u|WILLOW_GIT_PASSWORD=a:b%zz"},
		{"https://TOKEN:@h/r", "https://h/r", "WILLOW_GIT_USER=TOKEN|WILLOW_GIT_PASSWORD="},
		{"https://me%40x@h/r", "https://h/r", "GIT_CONFIG_VALUE_0=me@x"},
		{"https://h/r", "https://h/r", ""},
		{"ssh://git:CANARY@h:22/r", "ssh://git@h:22/r", ""},
		{"ssh://git@h/r", "ssh://git@h/r", ""},
		{"git@h:o/r", "git@h:o/r", ""},
		{"file:///srv/a@b/r", "file:///srv/a@b/r", ""},
		{"/srv/a:b@c/r", "/srv/a:b@c/r", ""},
	} {
		clean, env, err := splitGitLogin(c[0])
		if err != nil || clean != c[1] {
			t.Errorf("%q: got %q, %v", c[0], clean, err)
		}
		// The login is the last thing in the environment.
		if got := strings.Join(env, "|"); !strings.HasSuffix(got, c[2]) || (c[2] == "") != (got == "") {
			t.Errorf("%q: got environment %q", c[0], got)
		}
	}
	if _, _, err := splitGitLogin("https://u:CAN%0AARY@h/r"); err == nil || err.Error() != badAddress {
		t.Errorf("a login with a line break: got %v", err)
	}
}

// commandLines returns the command lines on this machine that name our own server.
func commandLines(address string) []string {
	var out []string
	files, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), address) {
			out = append(out, strings.ReplaceAll(string(b), "\x00", " "))
		}
	}
	return out
}

func TestAPasswordSyncsAndShowsOnNoCommandLine(t *testing.T) {
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("no git")
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("this git has no http-backend")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "--bare", "-b", "main", filepath.Join(dir, "srv", "r.git")).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	const password = `CAN/ARY@ +%'"$x\`
	var mu sync.Mutex
	var lines []string
	served := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen := commandLines(r.Host)
		user, pass, _ := r.BasicAuth()
		ok := user == "u" && pass == password
		mu.Lock()
		lines = append(lines, seen...)
		served = served || ok
		mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		(&cgi.Handler{Path: backend, Env: []string{
			"GIT_PROJECT_ROOT=" + filepath.Join(dir, "srv"), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=u",
		}}).ServeHTTP(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	remote := "http://u:CAN%2FARY%40%20+%25%27%22%24x%5C@" + host + "/r.git"

	first, err := InitRoom("r", filepath.Join(dir, "a"), nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := InitRoom("r", filepath.Join(dir, "b"), nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PostEvent(first, PostEventOptions{Author: "alice", Text: "one", Summary: "one"}); err != nil {
		t.Fatal(err)
	}
	for _, room := range []string{first, first, other} {
		if _, err := SyncGit(room, remote, "", 0); err != nil {
			t.Fatalf("sync: %v", err)
		}
	}
	got, err := LoadRoom(other)
	if err != nil || len(got.Delivered) != 1 {
		t.Fatalf("the second room got %v, %v", got, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !served {
		t.Error("the server never got the login")
	}
	if _, err := os.Stat("/proc/self/cmdline"); err == nil && len(lines) == 0 {
		t.Error("no git command line was seen")
	}
	for _, line := range lines {
		if strings.Contains(line, "CAN") {
			t.Errorf("a command line shows the password: %q", line)
		}
	}
	for _, room := range []string{first, other} {
		b, err := os.ReadFile(filepath.Join(room, ".sync-git", ".git", "config"))
		if err != nil || strings.Contains(string(b), "CAN") {
			t.Errorf("git's config: %v %s", err, b)
		}
	}
}
