package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
)

// fakeMattermost is a loopback Mattermost for the chain test: the bot's own
// id, one channel's posts, and a record of every post and reaction it is
// sent.
type fakeMattermost struct {
	mu        sync.Mutex
	order     map[string]any
	posted    []map[string]any
	reactions []map[string]any
	badAuth   int
}

func (f *fakeMattermost) handler(token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token {
			f.badAuth++
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v4/users/me":
			_, _ = w.Write([]byte(`{"id":"bot-user"}`))
		case r.Method == "GET" && r.URL.Path == "/api/v4/channels/chan-sumac/posts":
			out := map[string]any{"order": []string{"post1"}, "posts": map[string]any{"post1": f.order}}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v4/channels/"):
			_, _ = w.Write([]byte(`{"order":[],"posts":{}}`))
		case r.Method == "POST" && r.URL.Path == "/api/v4/posts":
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			f.posted = append(f.posted, m)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"new"}`))
		case r.Method == "POST" && r.URL.Path == "/api/v4/reactions":
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			f.reactions = append(f.reactions, m)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.Error(w, "{}", http.StatusNotFound)
		}
	})
}

// said reports whether a post with message was sent to channel.
func (f *fakeMattermost) said(channel, message string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.posted {
		if p["channel_id"] == channel && p["message"] == message {
			return true
		}
	}
	return false
}

// answered reports whether the order got any answer: the mark of a sent
// prompt, or a line in its thread.
func (f *fakeMattermost) answered() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reactions {
		if r["post_id"] == "post1" {
			return true
		}
	}
	for _, p := range f.posted {
		if p["root_id"] == "post1" {
			return true
		}
	}
	return false
}

func waitChain(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The whole chain with the real parts: this server on a real socket, the
// shipped mattermost policy run by python3 and placed as a plugin by the
// kernel, and a loopback Mattermost. An order in the lead's channel reaches
// the lead's pane and is copied to the steward as a note, and when the
// lead's turn ends its last words are posted to the channel. The policy
// gets the report only because the operator listed the label for it.
//
// The first run of this test found a rule no fake had shown: the server
// refuses a plugin's prompt to a pane that runs with no fence.
func TestTheMattermostDoorCarriesAnOrderInAndAReportOut(t *testing.T) {
	if !peerPIDSupported {
		t.Skip("this system names no peer pid")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "plugins", "mattermost", "mattermost.py"))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := reportServer(t)
	if len(s.cfg.SocketPath) > 100 {
		t.Skip("the temp dir is too long for a unix socket path")
	}
	s.RegisterFloorCommands()
	// A plugin may type only into a fenced pane, as a fenced pane may. On a
	// floor the fence is on by default; the test pane is a bare sh, so the
	// test marks it fenced the way a started fence would.
	s.liveMu.Lock()
	s.live["w1:p1"].fenced = true
	s.liveMu.Unlock()
	// The floor's steward is a pane of its own, and the door's table names
	// no steward_label: the door learns the label from the floor.
	got := roundTrip(t, s, strings.Replace(paneCreate, "%s", t.TempDir(), 1))
	desk, _ := result(t, got[0])["pane"].(string)
	t.Cleanup(func() { closePane(t, s, desk) })
	if err := s.updatePane(desk, func(p *layout.Pane) { p.Label = "desk" }); err != nil {
		t.Fatal(err)
	}
	s.talkMu.Lock()
	s.setSteward(desk)
	s.talkMu.Unlock()
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	s.SetPlugins(map[string]PluginSpec{"mattermost": {
		Needs:   []string{"pane.list", "pane.send_text", "floor.note"},
		Listens: []string{"report"},
		Reports: []string{"Sumac"},
	}})

	const token = "fake-bot-token"
	now := time.Now().UnixMilli()
	fake := &fakeMattermost{order: map[string]any{
		"id": "post1", "channel_id": "chan-sumac", "user_id": "owner-user", "message": "run the suite again",
		"create_at": now - 1000, "update_at": now - 1000, "delete_at": 0, "type": "", "root_id": "",
		"props": map[string]any{}, "file_ids": []string{},
	}}
	srv := httptest.NewServer(fake.handler(token))
	defer srv.Close()

	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "bot.token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(dir, "door.json")
	if err := os.WriteFile(stateFile, []byte(fmt.Sprintf(`{"chan-sumac": %d}`, now-5000)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{
		"url": srv.URL, "token_file": tokenFile, "state_file": stateFile, "poll_seconds": 0.2,
		"channels":    map[string]string{"chan-sumac": "Sumac", "chan-desk": "desk"},
		"allow_users": map[string]string{"owner-user": "the owner"},
	})
	var stderr strings.Builder
	cmd := exec.Command(python, script)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir,
		"COPPICE_SOCKET=" + s.cfg.SocketPath, "COPPICE_PLUGIN=mattermost", "COPPICE_PLUGIN_CONFIG=" + string(cfg),
	}
	cmd.Stderr = &stderr
	if _, err := s.LaunchPlugin("mattermost", func() (int, error) {
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		return cmd.Process.Pid, nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		s.PluginExited(cmd.Process.Pid)
		if t.Failed() {
			t.Logf("the policy's stderr:\n%s", stderr.String())
			fake.mu.Lock()
			t.Logf("posted: %v\nreactions: %v", fake.posted, fake.reactions)
			fake.mu.Unlock()
			got := roundTrip(t, s, `{"id":"n","cmd":"floor.notes"}`)
			t.Logf("notes: %+v", got[0])
		}
		if strings.Contains(stderr.String(), token) {
			t.Errorf("the policy printed its token")
		}
	})

	// In: the order reaches the server as a prompt for Sumac's pane, the
	// channel gets the server's answer, and the steward gets the copy.
	waitChain(t, "an answer to the order in the channel", fake.answered)
	notes := func() string {
		got := roundTrip(t, s, `{"id":"n","cmd":"floor.notes"}`)
		b, _ := json.Marshal(got[0].Result)
		return string(b)
	}
	waitChain(t, "the copy of the order as a floor note", func() bool {
		return strings.Contains(notes(), "order to Sumac from the owner: run the suite again")
	})
	waitChain(t, "the copy of the order in the floor's steward's channel", func() bool {
		return fake.said("chan-desk", "Order to Sumac from the owner: run the suite again\n"+srv.URL+"/_redirect/pl/post1")
	})
	if n := notes(); !strings.Contains(n, "pane.send_text") {
		t.Fatalf("no note records the policy's pane.send_text: %s", n)
	}

	// Out: Sumac's turn ends, and its last words are posted to its channel.
	endTurn(t, s)
	waitChain(t, "the report in the channel", func() bool {
		return fake.said("chan-sumac", "A fake reply with no time.")
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.badAuth != 0 {
		t.Fatalf("%d requests came without the token", fake.badAuth)
	}
}
