package tui

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"
)

func fakeSwapServer(t *testing.T) (sock string, got func() []map[string]any) {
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
					reply := `{"id":"1","ok":true,"result":{"panes":[],"tasks":[]}}`
					switch req["cmd"] {
					case "agent.set_model":
						reply = `{"id":"1","ok":true,"result":{"when":"queued"}}`
						fallthrough
					case "agent.set_route":
						mu.Lock()
						sets = append(sets, req)
						mu.Unlock()
					case "agent.move":
						reply = `{"id":"1","ok":true,"result":{"pane":"w1:p2","when":"queued"}}`
						if p, _ := req["preview"].(bool); p {
							reply = `{"id":"1","ok":true,"result":{"tokens":3200,"trimmed":true,"conversation":38000,"messages":5}}`
						}
						mu.Lock()
						sets = append(sets, req)
						mu.Unlock()
					}
					_, _ = c.Write([]byte(reply + "\n"))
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

func typeLine(t *testing.T, f *floor, line string) {
	t.Helper()
	for _, c := range line {
		handleAll(t, f, key{kind: keyByte, b: byte(c)})
	}
	handleAll(t, f, key{kind: keyByte, b: '\r'})
}

func openPaletteSwap(t *testing.T, f *floor) {
	t.Helper()
	p := OpenPalette(f.m)
	p.Mode = PaletteSwap
	p.TargetID = f.m.activeConversation()
	f.m.Palette = p
}

func TestPaletteSwapModelSendsAtOnce(t *testing.T) {
	sock, got := fakeSwapServer(t)
	m := &Model{Rows: []Row{{ID: "w1:p1", Label: "auth", State: "idle", Harness: "claude", Kind: "pty"}}}
	m.SelectConversation("w1:p1")
	f := testFloor(m, 120)
	f.o.Socket = sock

	openPaletteSwap(t, f)
	typeLine(t, f, "model opus")
	sets := got()
	if len(sets) != 1 || sets[0]["cmd"] != "agent.set_model" || sets[0]["pane"] != "w1:p1" || sets[0]["model"] != "opus" {
		t.Fatalf("requests %v", sets)
	}
	if want := "auth switches to opus at its next idle prompt."; m.Message != want {
		t.Fatalf("message %q, want %q", m.Message, want)
	}
	if m.Palette != nil {
		t.Fatal("palette stayed open")
	}
}

func TestPaletteSwapRouteAsksFirstAndEnterRestarts(t *testing.T) {
	sock, got := fakeSwapServer(t)
	m := &Model{Rows: []Row{{ID: "w1:p1", Label: "auth", State: "idle", Harness: "claude", Kind: "pty"}}}
	m.SelectConversation("w1:p1")
	f := testFloor(m, 120)
	f.o.Socket = sock

	openPaletteSwap(t, f)
	typeLine(t, f, "route router")
	if len(got()) != 0 {
		t.Fatalf("route swapped before confirmation: %v", got())
	}
	if m.Confirm != "w1:p1" || m.ConfirmRoute != "router" {
		t.Fatalf("confirm: %q %q", m.Confirm, m.ConfirmRoute)
	}
	handleAll(t, f, key{kind: keyByte, b: '\r'})
	sets := got()
	if len(sets) != 1 || sets[0]["cmd"] != "agent.set_route" || sets[0]["route"] != "router" {
		t.Fatalf("requests %v", sets)
	}
}

func TestPaletteSwapLoopPreviewsAndEscCancels(t *testing.T) {
	sock, got := fakeSwapServer(t)
	m := &Model{Rows: []Row{{ID: "w1:p1", Label: "auth", State: "idle", Harness: "claude", Kind: "pty"}}}
	m.SelectConversation("w1:p1")
	f := testFloor(m, 120)
	f.o.Socket = sock

	openPaletteSwap(t, f)
	typeLine(t, f, "loop sprig")
	if m.Confirm != "w1:p1" || m.ConfirmLoop != "sprig" {
		t.Fatalf("confirm loop: %q %q", m.Confirm, m.ConfirmLoop)
	}
	handleAll(t, f, key{kind: keyEsc})
	if m.Confirm != "" {
		t.Fatal("Esc did not cancel loop move")
	}
	if len(got()) != 1 || got()[0]["preview"] != true {
		t.Fatalf("expected only preview call, got %v", got())
	}
}

func TestSwapsCapabilities(t *testing.T) {
	if mdl, rtr, lp := swaps(Row{Harness: "sprig", Kind: KindHeadless}); !mdl || rtr || !lp {
		t.Fatalf("sprig headless: model %v route %v loop %v", mdl, rtr, lp)
	}
	if mdl, rtr, lp := swaps(Row{Harness: "codex"}); mdl || rtr || lp {
		t.Fatalf("codex: model %v route %v loop %v", mdl, rtr, lp)
	}
}
