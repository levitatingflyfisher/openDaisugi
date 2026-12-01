package tui

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func fakeModeServer(t *testing.T) (sock string, got func() []map[string]any) {
	t.Helper()
	sock = filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	var sets []map[string]any
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req map[string]any
					_ = json.Unmarshal(sc.Bytes(), &req)
					if req["cmd"] == "agent.set_mode" {
						mu.Lock()
						sets = append(sets, req)
						mu.Unlock()
					}
					_, _ = c.Write([]byte(`{"id":"1","ok":true,"result":{"panes":[],"tasks":[]}}` + "\n"))
				}
			}(c)
		}
	}()
	return sock, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), sets...)
	}
}

func TestStackLineShowsTheMarkerTheOwnerSet(t *testing.T) {
	p := map[string]any{"stack": map[string]any{"loop": "claude",
		"daisugi": map[string]any{"mode": "enforcing", "armed": true, "marker": "watching"}}}
	if got := stackText(p); got != "claude · daisugi enforcing → watching" {
		t.Fatalf("stack line %q", got)
	}
	p["stack"].(map[string]any)["daisugi"] = map[string]any{"mode": "watching", "armed": true, "marker": "watching"}
	if got := stackText(p); got != "claude · daisugi watching" {
		t.Fatalf("stack line %q", got)
	}
	if mode, marker := daisugiOf(p); mode != "watching" || marker != "watching" {
		t.Fatalf("daisugiOf = %q %q", mode, marker)
	}
	if mode, marker := daisugiOf(map[string]any{}); mode != "" || marker != "" {
		t.Fatalf("daisugiOf of nothing = %q %q", mode, marker)
	}
}

func TestStackLineSaysWhenTheWardenRefusesItsState(t *testing.T) {
	p := map[string]any{"stack": map[string]any{"loop": "claude",
		"daisugi": map[string]any{"mode": "enforcing", "armed": true, "marker": "refused",
			"markerNote": "/g: is writable by group or others (fix: chmod 700 '/g')"}}}
	if got := stackText(p); got != "claude · daisugi enforcing (warden state refused)" {
		t.Fatalf("stack line %q", got)
	}
}

func TestConfirmModeSetsWatchingOnEnterAndCancelsOnEsc(t *testing.T) {
	sock, got := fakeModeServer(t)
	m := &Model{Rows: []Row{{ID: "w1:p1", Label: "auth", State: "idle", Mode: "enforcing"}}}
	m.SelectConversation("w1:p1")
	f := testFloor(m, 120)
	f.o.Socket = sock

	m.Confirm, m.ConfirmMode = "w1:p1", true
	handleAll(t, f, key{kind: keyEsc})
	if len(got()) != 0 || m.Confirm != "" || m.ConfirmMode {
		t.Fatalf("Esc did not cancel mode confirm: %v %q", got(), m.Confirm)
	}

	m.Confirm, m.ConfirmMode = "w1:p1", true
	handleAll(t, f, key{kind: keyByte, b: '\r'})
	sets := got()
	if len(sets) != 1 || sets[0]["pane"] != "w1:p1" || sets[0]["mode"] != "watching" {
		t.Fatalf("set_mode requests %v", sets)
	}
	if !strings.Contains(m.Message, "watches from its next tool call") {
		t.Fatalf("message = %q", m.Message)
	}
}
