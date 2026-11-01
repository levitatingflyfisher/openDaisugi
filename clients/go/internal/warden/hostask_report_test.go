package warden

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The pane is blocked the moment the warden asks: the Go twin of the
// coppice-report tests in tests/test_warden_host_ask.py. coppice holds
// typing into a pane at a permission prompt, but the screen and the
// Notification hook show the prompt only after Claude Code draws it. The
// warden marks the pane blocked through the coppice socket when it answers
// ask, with the harness ask id, so the hold starts first. Best effort: a
// missing or silent socket still gets the ask.

type fakeCoppice struct {
	path string
	ln   net.Listener
	mu   sync.Mutex
	reqs []map[string]any
	wg   sync.WaitGroup
}

func newFakeCoppice(t *testing.T, answer bool) *fakeCoppice {
	t.Helper()
	dir, err := os.MkdirTemp("", "cs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeCoppice{path: filepath.Join(dir, "c.sock")}
	if f.ln, err = net.Listen("unix", f.path); err != nil {
		t.Fatal(err)
	}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for {
			c, err := f.ln.Accept()
			if err != nil {
				return
			}
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			line, _ := bufio.NewReader(c).ReadBytes('\n')
			var req map[string]any
			if json.Unmarshal(line, &req) == nil {
				f.mu.Lock()
				f.reqs = append(f.reqs, req)
				f.mu.Unlock()
				if answer {
					_, _ = c.Write([]byte(`{"id":"r","ok":true}` + "\n"))
				} else {
					time.Sleep(time.Second)
				}
			}
			c.Close()
		}
	}()
	return f
}

func (f *fakeCoppice) close() []map[string]any {
	f.ln.Close()
	f.wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	var evs []map[string]any
	for _, r := range f.reqs {
		if r["cmd"] == "pane.report_state" {
			ev, _ := r["event"].(map[string]any)
			evs = append(evs, ev)
		}
	}
	return evs
}

func TestTheAskMarksThePaneBlockedThroughCoppice(t *testing.T) {
	h := newAskHome(t, true)
	f := newFakeCoppice(t, true)
	h.env = append(h.env, "COPPICE_SOCK="+f.path, "COPPICE_PANE=w1:p3")
	t0 := float64(time.Now().Unix())
	askReason(t, "unread", h.call(t, "Bash", unread(), "default", "enforce", "claude", true))
	evs := f.close()
	if len(evs) != 1 || evs[0]["state"] != "blocked" || evs[0]["source"] != "warden" {
		t.Fatalf("want one blocked report from the warden, got %v", evs)
	}
	ask, _ := evs[0]["ask"].(map[string]any)
	if ask["id"] != "harness" {
		t.Fatalf("ask id %v, want harness", ask["id"])
	}
	if d, _ := ask["deadline"].(float64); d <= t0 {
		t.Fatalf("ask deadline %v is not after %v", ask["deadline"], t0)
	}
	if v, _ := evs[0]["verdict"].(map[string]any); v["decision"] != "ask" {
		t.Fatalf("verdict %v, want ask", v)
	}
}

func TestAnAllowStillReportsWorking(t *testing.T) {
	h := newAskHome(t, true)
	f := newFakeCoppice(t, true)
	h.env = append(h.env, "COPPICE_SOCK="+f.path, "COPPICE_PANE=w1:p3")
	h.call(t, "Bash", map[string]any{"command": "ls"}, "default", "enforce", "claude", true)
	if evs := f.close(); len(evs) != 1 || evs[0]["state"] != "working" || evs[0]["ask"] != nil {
		t.Fatalf("want one working report, got %v", evs)
	}
}

func TestTheAskHappensWhenCoppiceCannotTakeTheReport(t *testing.T) {
	for _, kind := range []string{"missing", "silent"} {
		h := newAskHome(t, true)
		sock := filepath.Join(t.TempDir(), "gone.sock")
		var f *fakeCoppice
		if kind == "silent" {
			f = newFakeCoppice(t, false)
			sock = f.path
		}
		h.env = append(h.env, "COPPICE_SOCK="+sock, "COPPICE_PANE=w1:p3")
		start := time.Now()
		askReason(t, kind, h.call(t, "Bash", unread(), "default", "enforce", "claude", true))
		if time.Since(start) > 5*time.Second {
			t.Fatalf("%s: the ask took %v", kind, time.Since(start))
		}
		if f != nil {
			f.close()
		}
	}
}
